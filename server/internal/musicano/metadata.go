package musicano

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type metadata struct {
	Title, Artist, Album, AlbumArtist, Genre, Format, Lyrics, AudioDigest string
	TrackNo, Disc, Year, SampleRate, BitDepth, Bitrate                    int
	DurationMS                                                            int64
	Artwork                                                               bool
}

func intValue(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

func (a *App) probe(ctx context.Context, file *os.File, path, digest string) metadata {
	ext := filepath.Ext(path)
	m := metadata{Title: strings.TrimSuffix(filepath.Base(path), ext), Format: strings.TrimPrefix(strings.ToLower(ext), "."), AudioDigest: digest}
	if m.Format == "flac" {
		if audioDigest, err := flacDigest(ctx, file); err == nil {
			m.AudioDigest = audioDigest
		}
		if tags, err := inspectFLAC(file, &m); err == nil {
			applyTags(&m, tags)
			return m
		}
	}
	if a.cfg.FFprobe == "" {
		return m
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return m
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.cfg.FFprobe, "-v", "error", "-protocol_whitelist", "pipe", "-show_format", "-show_streams", "-of", "json", "-i", "pipe:0")
	cmd.Stdin = contextReader{ctx, file}
	out, err := limitedOutput(cmd, 2<<20)
	if err != nil {
		return m
	}
	var result struct {
		Format struct {
			Duration string `json:"duration"`
			Bitrate  string `json:"bit_rate"`
			Tags     map[string]string
		}
		Streams []struct {
			CodecType   string `json:"codec_type"`
			CodecName   string `json:"codec_name"`
			SampleRate  string `json:"sample_rate"`
			Bits        int    `json:"bits_per_sample"`
			RawBits     string `json:"bits_per_raw_sample"`
			Bitrate     string `json:"bit_rate"`
			Duration    string `json:"duration"`
			Disposition struct {
				Attached int `json:"attached_pic"`
			}
			Tags map[string]string
		}
	}
	if json.Unmarshal(out, &result) != nil {
		return m
	}
	tags := map[string]string{}
	for key, value := range result.Format.Tags {
		tags[strings.ToLower(key)] = value
	}
	m.Bitrate = intValue(result.Format.Bitrate)
	duration, _ := strconv.ParseFloat(result.Format.Duration, 64)
	m.DurationMS = int64(duration * 1000)
	audioFound := false
	for _, s := range result.Streams {
		m.Artwork = m.Artwork || s.Disposition.Attached == 1
		if s.CodecType != "audio" || audioFound {
			continue
		}
		audioFound = true
		if s.CodecName == "alac" {
			m.Format = "alac"
		}
		m.SampleRate = intValue(s.SampleRate)
		m.BitDepth = max(s.Bits, intValue(s.RawBits))
		if n := intValue(s.Bitrate); n > 0 {
			m.Bitrate = n
		}
		if m.DurationMS == 0 {
			duration, _ = strconv.ParseFloat(s.Duration, 64)
			m.DurationMS = int64(duration * 1000)
		}
		for key, value := range s.Tags {
			key = strings.ToLower(key)
			if tags[key] == "" {
				tags[key] = value
			}
		}
	}
	applyTags(&m, tags)
	return m
}

func applyTags(m *metadata, tags map[string]string) {
	if tags["title"] != "" {
		m.Title = tags["title"]
	}
	m.Artist, m.Album, m.Genre = tags["artist"], tags["album"], tags["genre"]
	m.AlbumArtist = firstTag(tags, "albumartist", "album_artist")
	if m.AlbumArtist == "" && tags["compilation"] == "1" {
		m.AlbumArtist = "Various Artists"
	}
	m.Lyrics = firstTag(tags, "lyrics", "unsyncedlyrics")
	track, _, _ := strings.Cut(firstTag(tags, "tracknumber", "track"), "/")
	disc, _, _ := strings.Cut(firstTag(tags, "discnumber", "disc"), "/")
	date, _, _ := strings.Cut(tags["date"], "-")
	m.TrackNo, m.Disc, m.Year = intValue(track), intValue(disc), intValue(date)
}

func firstTag(tags map[string]string, keys ...string) string {
	for _, key := range keys {
		if tags[key] != "" {
			return tags[key]
		}
	}
	return ""
}

func inspectFLAC(file *os.File, m *metadata) (map[string]string, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	blocks, err := readFLACMetadata(file)
	if err != nil {
		return nil, err
	}
	info := binary.BigEndian.Uint64(blocks[0].data[10:18])
	m.SampleRate = int(info >> 44)
	m.BitDepth = int((info>>36)&31) + 1
	if m.SampleRate > 0 {
		m.DurationMS = int64(info&0xfffffffff) * 1000 / int64(m.SampleRate)
		if stat, err := file.Stat(); err == nil && m.DurationMS > 0 {
			m.Bitrate = int(stat.Size() * 8000 / m.DurationMS)
		}
	}
	tags := map[string]string{}
	for _, block := range blocks {
		if block.kind == 6 {
			m.Artwork = true
		}
		if block.kind != 4 {
			continue
		}
		reader := bytes.NewReader(block.data)
		if _, err := readSizedString(reader); err != nil {
			return nil, err
		}
		var count uint32
		if err := binary.Read(reader, binary.LittleEndian, &count); err != nil || uint64(count) > uint64(reader.Len()/4) {
			return nil, errors.New("invalid Vorbis comments")
		}
		for range count {
			tag, err := readSizedString(reader)
			if err != nil {
				return nil, err
			}
			key, value, ok := strings.Cut(tag, "=")
			if !ok {
				continue
			}
			key = strings.ToLower(key)
			if key == "artist" && tags[key] != "" {
				tags[key] += "; " + value
			} else if tags[key] == "" {
				tags[key] = value
			}
		}
	}
	return tags, nil
}

func limitedOutput(cmd *exec.Cmd, maxSize int64) ([]byte, error) {
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	data, readErr := io.ReadAll(io.LimitReader(pipe, maxSize+1))
	if readErr != nil || int64(len(data)) > maxSize {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, errors.New("media helper output exceeds limit or could not be read")
	}
	return data, cmd.Wait()
}

func flacDigest(ctx context.Context, r io.ReadSeeker) (string, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return "", err
	}
	if string(header[:]) != "fLaC" {
		return "", errors.New("invalid FLAC signature")
	}
	h := sha256.New()
	for block := 0; block < 256; block++ {
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return "", err
		}
		size := int64(binary.BigEndian.Uint32(header[:]) & 0xffffff)
		if header[0]&0x7f == 0 {
			if size != 34 || block != 0 {
				return "", errors.New("invalid FLAC stream info")
			}
			if _, err := io.CopyN(h, r, size); err != nil {
				return "", err
			}
		} else if _, err := r.Seek(size, io.SeekCurrent); err != nil {
			return "", err
		}
		if header[0]&0x80 != 0 {
			count, err := io.Copy(h, contextReader{ctx, r})
			if err != nil {
				return "", err
			}
			if count == 0 {
				return "", errors.New("missing FLAC audio frames")
			}
			return hex.EncodeToString(h.Sum(nil)), nil
		}
	}
	return "", errors.New("too many FLAC metadata blocks")
}
