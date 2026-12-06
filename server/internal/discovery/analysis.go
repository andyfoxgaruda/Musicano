package discovery

import (
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math"
	"math/cmplx"
	"os/exec"
	"time"
)

const (
	analysisRate = 16000
	windowSize   = 1024
	maxSeconds   = 90
)

var frequencyBands = [...]float64{80, 160, 320, 640, 1280, 2560, 5120, 8000}

// Features describe one bounded sample of decoded audio. Energy and dynamics
// use a normalized PCM scale. Bands contain the relative spectral distribution.
type Features struct {
	Bands      [len(frequencyBands)]float64 `json:"bands"`
	Energy     float64                      `json:"energy"`
	Dynamics   float64                      `json:"dynamics"`
	Brightness float64                      `json:"brightness"`
	ZeroCross  float64                      `json:"zero_crossing"`
	Tempo      float64                      `json:"tempo_bpm,omitempty"`
	Pulse      float64                      `json:"pulse_strength"`
}

func (s *Service) analyzeNext(ctx context.Context) (bool, error) {
	var id int64
	var digest string
	err := s.db.QueryRowContext(ctx, `
SELECT t.id,t.digest FROM tracks t
WHERE t.id>? AND t.available=1 AND t.digest<>''
AND (SELECT paused FROM analysis_control WHERE id=1)=0
AND NOT EXISTS(SELECT 1 FROM audio_analysis a WHERE a.digest=t.digest AND a.model=?)
ORDER BY t.id LIMIT 1`, s.scanAfter, modelVersion).Scan(&id, &digest)
	if errors.Is(err, sql.ErrNoRows) {
		if s.scanAfter != 0 {
			s.scanAfter = 0
			return true, nil
		}
		return false, nil
	}
	if err != nil {
		return false, err
	}
	s.scanAfter = id
	s.active.Store(id)
	defer s.active.Store(0)
	workCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	features, workErr := s.decode(workCtx, id)
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	state := "failed"
	var vector any
	if workErr == nil {
		encoded, err := json.Marshal(features)
		if err != nil {
			return false, err
		}
		state, vector = "ready", string(encoded)
	}
	_, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO audio_analysis(digest,model,state,vector,updated_at)
SELECT ?,?,?,?,? WHERE EXISTS(SELECT 1 FROM tracks WHERE id=? AND digest=? AND available=1)`,
		digest, modelVersion, state, vector, time.Now().Unix(), id, digest)
	return true, err
}

func (s *Service) decode(ctx context.Context, id int64) (Features, error) {
	file, err := s.open(ctx, id)
	if err != nil {
		return Features{}, err
	}
	defer file.Close()
	cmd := exec.CommandContext(ctx, s.ffmpeg,
		"-nostdin", "-loglevel", "error", "-threads", "1", "-filter_threads", "1",
		"-protocol_whitelist", "pipe", "-i", "pipe:0", "-map", "0:a:0", "-vn", "-sn", "-dn",
		"-t", "90", "-ac", "1", "-ar", "16000", "-f", "s16le", "pipe:1")
	cmd.Stdin = file
	cmd.Stderr = io.Discard
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return Features{}, err
	}
	if err := cmd.Start(); err != nil {
		return Features{}, err
	}
	features, featureErr := measurePCM(stdout)
	stdout.Close()
	if err := cmd.Wait(); err != nil {
		return Features{}, err
	}
	return features, featureErr
}

func measurePCM(raw io.Reader) (Features, error) {
	input := io.LimitReader(raw, analysisRate*maxSeconds*2)
	var (
		features                                Features
		levels                                  []float64
		binMap                                  [windowSize / 2]int
		window                                  [windowSize]float64
		frame                                   [windowSize]complex128
		buffer                                  [windowSize * 2]byte
		energy, crosses, brightness, totalPower float64
		samples, loudFrames                     int
	)
	for i := range window {
		window[i] = 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/(windowSize-1))
	}
	for i := range binMap {
		for float64(i)*analysisRate/windowSize >= frequencyBands[binMap[i]] && binMap[i] < len(frequencyBands)-1 {
			binMap[i]++
		}
	}
	for {
		n, err := io.ReadFull(input, buffer[:])
		if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return Features{}, err
		}
		count := n / 2
		if count == 0 {
			break
		}
		var square, previous float64
		clear(frame[:])
		for i := 0; i < count; i++ {
			value := float64(int16(binary.LittleEndian.Uint16(buffer[2*i:]))) / 32768
			square += value * value
			if i > 0 && (value < 0) != (previous < 0) {
				crosses++
			}
			previous = value
			frame[i] = complex(value*window[i], 0)
		}
		samples += count
		energy += square
		level := math.Sqrt(square / float64(count))
		levels = append(levels, level)
		if level > 0.001 {
			loudFrames++
			fft(frame[:])
			for i := 1; i < len(binMap); i++ {
				value := frame[i]
				power := real(value)*real(value) + imag(value)*imag(value)
				features.Bands[binMap[i]] += power
				brightness += power * float64(i) / float64(len(binMap))
				totalPower += power
			}
		}
	}
	if samples < analysisRate/10 {
		return Features{}, errors.New("insufficient decoded audio")
	}
	features.Energy = math.Sqrt(energy / float64(samples))
	features.ZeroCross = crosses / float64(samples)
	if loudFrames > 0 && totalPower > 0 {
		for i := range features.Bands {
			features.Bands[i] /= totalPower
		}
		features.Brightness = brightness / totalPower
	}
	for _, level := range levels {
		features.Dynamics += (level - features.Energy) * (level - features.Energy)
	}
	features.Dynamics = math.Sqrt(features.Dynamics / float64(len(levels)))
	features.Tempo, features.Pulse = tempo(levels)
	return features, nil
}

func fft(values []complex128) {
	for i, reversed := 1, 0; i < len(values); i++ {
		bit := len(values) >> 1
		for reversed&bit != 0 {
			reversed ^= bit
			bit >>= 1
		}
		reversed ^= bit
		if i < reversed {
			values[i], values[reversed] = values[reversed], values[i]
		}
	}
	for block := 2; block <= len(values); block <<= 1 {
		step := cmplx.Rect(1, -2*math.Pi/float64(block))
		for start := 0; start < len(values); start += block {
			rotation := complex(1, 0)
			for j := start; j < start+block/2; j++ {
				opposite := j + block/2
				a, b := values[j], values[opposite]*rotation
				values[j], values[opposite] = a+b, a-b
				rotation *= step
			}
		}
	}
}

func tempo(levels []float64) (bpm, pulse float64) {
	if len(levels) < 60 {
		return 0, 0
	}
	var sum float64
	onsets := make([]float64, len(levels)-1)
	for i := 1; i < len(levels); i++ {
		onsets[i-1] = max(0, levels[i]-levels[i-1])
		sum += onsets[i-1]
	}
	if sum < 0.05 {
		return 0, 0
	}
	mean := sum / float64(len(onsets))
	for i := range onsets {
		onsets[i] -= mean
	}
	const framesPerMinute = 60.0 * analysisRate / windowSize
	for lag := 5; lag <= 16; lag++ {
		var dot, a, b float64
		for i := lag; i < len(onsets); i++ {
			left, right := onsets[i], onsets[i-lag]
			dot, a, b = dot+left*right, a+left*left, b+right*right
		}
		if a*b > 1e-12 {
			correlation := dot / math.Sqrt(a*b)
			if correlation > pulse+0.02 {
				pulse, bpm = correlation, framesPerMinute/float64(lag)
			}
		}
	}
	if pulse < 0.18 {
		return 0, 0
	}
	return bpm, pulse
}
