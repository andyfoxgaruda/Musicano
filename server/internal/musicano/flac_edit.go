package musicano

import (
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

type flacBlock struct {
	kind byte
	data []byte
}

func readFLACMetadata(src io.Reader) ([]flacBlock, error) {
	header := [4]byte{}
	if _, err := io.ReadFull(src, header[:]); err != nil || string(header[:]) != "fLaC" {
		return nil, fs.ErrInvalid
	}
	var blocks []flacBlock
	total := 0
	for len(blocks) < 256 {
		if _, err := io.ReadFull(src, header[:]); err != nil {
			return nil, fs.ErrInvalid
		}
		size := int(binary.BigEndian.Uint32(header[:]) & 0xffffff)
		total += size
		if total > 32<<20 {
			return nil, fs.ErrInvalid
		}
		block := flacBlock{header[0] & 0x7f, make([]byte, size)}
		if _, err := io.ReadFull(src, block.data); err != nil {
			return nil, fs.ErrInvalid
		}
		if len(blocks) == 0 && (block.kind != 0 || size != 34) {
			return nil, fs.ErrInvalid
		}
		blocks = append(blocks, block)
		if header[0]&0x80 != 0 {
			return blocks, nil
		}
	}
	return nil, fs.ErrInvalid
}

func writeFLAC(dst io.Writer, src io.Reader, blocks []flacBlock) error {
	if _, err := io.WriteString(dst, "fLaC"); err != nil {
		return err
	}
	for i, block := range blocks {
		if len(block.data) > 0xffffff {
			return fs.ErrInvalid
		}
		header := [4]byte{}
		binary.BigEndian.PutUint32(header[:], uint32(len(block.data)))
		header[0] = block.kind
		if i == len(blocks)-1 {
			header[0] |= 0x80
		}
		if _, err := dst.Write(header[:]); err != nil {
			return err
		}
		if _, err := dst.Write(block.data); err != nil {
			return err
		}
	}
	_, err := io.Copy(dst, src)
	return err
}

func readSizedString(r *bytes.Reader) (string, error) {
	var size uint32
	if err := binary.Read(r, binary.LittleEndian, &size); err != nil || uint64(size) > uint64(r.Len()) {
		return "", fs.ErrInvalid
	}
	data := make([]byte, size)
	_, err := io.ReadFull(r, data)
	return string(data), err
}

func updateTags(blocks []flacBlock, desired map[string]string) ([]flacBlock, error) {
	index := -1
	vendor := "Musicano"
	tags := []string{}
	for i, block := range blocks {
		if block.kind != 4 {
			continue
		}
		if index != -1 {
			return nil, fs.ErrInvalid
		}
		index = i
		reader := bytes.NewReader(block.data)
		var err error
		if vendor, err = readSizedString(reader); err != nil {
			return nil, err
		}
		var count uint32
		if err = binary.Read(reader, binary.LittleEndian, &count); err != nil || uint64(count) > uint64(reader.Len()/4) {
			return nil, fs.ErrInvalid
		}
		for range count {
			tag, err := readSizedString(reader)
			if err != nil {
				return nil, err
			}
			key, _, _ := strings.Cut(tag, "=")
			if _, replace := desired[strings.ToLower(key)]; !replace {
				tags = append(tags, tag)
			}
		}
	}
	for _, key := range []string{"title", "artist", "album", "albumartist", "genre", "date", "tracknumber", "discnumber", "lyrics"} {
		if value := desired[key]; value != "" {
			tags = append(tags, strings.ToUpper(key)+"="+value)
		}
	}
	buffer := new(bytes.Buffer)
	writeString := func(value string) {
		binary.Write(buffer, binary.LittleEndian, uint32(len(value)))
		buffer.WriteString(value)
	}
	writeString(vendor)
	binary.Write(buffer, binary.LittleEndian, uint32(len(tags)))
	for _, tag := range tags {
		writeString(tag)
	}
	replacement := flacBlock{4, buffer.Bytes()}
	if index == -1 {
		return append(blocks, replacement), nil
	}
	blocks[index] = replacement
	return blocks, nil
}

func (a *App) editMetadata(w http.ResponseWriter, r *http.Request) {
	var desired map[string]string
	if !decode(w, r, &desired) {
		return
	}
	if len(desired) == 0 {
		jsonError(w, 400, "provide at least one tag")
		return
	}
	for k, v := range desired {
		switch k {
		case "title", "artist", "album", "albumartist", "genre", "date", "tracknumber", "discnumber", "lyrics":
			if len(v) <= 65536 && utf8.ValidString(v) && !strings.ContainsRune(v, 0) {
				continue
			}
		}
		jsonError(w, 400, "unsupported tag or invalid value")
		return
	}
	a.editFLAC(w, r, "file.tags", func(blocks []flacBlock) ([]flacBlock, error) { return updateTags(blocks, desired) })
}

func (a *App) editArtwork(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Image string `json:"image_base64"`
	}
	if !decodeLimit(w, r, &input, 7<<20) {
		return
	}
	data, err := base64.StdEncoding.DecodeString(input.Image)
	if err != nil || len(data) == 0 || len(data) > 5<<20 {
		jsonError(w, 400, "invalid image or image exceeds 5 MiB")
		return
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width > 8192 || cfg.Height > 8192 || (format != "jpeg" && format != "png") {
		jsonError(w, 400, "use an embedded JPEG or PNG up to 8192 pixels per side")
		return
	}
	buffer := new(bytes.Buffer)
	write := func(n uint32) { binary.Write(buffer, binary.BigEndian, n) }
	mime := "image/" + format
	write(3)
	write(uint32(len(mime)))
	buffer.WriteString(mime)
	write(0)
	write(uint32(cfg.Width))
	write(uint32(cfg.Height))
	write(0)
	write(0)
	write(uint32(len(data)))
	buffer.Write(data)
	a.editFLAC(w, r, "file.artwork", func(blocks []flacBlock) ([]flacBlock, error) {
		newBlocks := blocks[:0]
		for _, block := range blocks {
			if block.kind == 6 && len(block.data) >= 4 && binary.BigEndian.Uint32(block.data) == 3 {
				continue
			}
			newBlocks = append(newBlocks, block)
		}
		return append(newBlocks, flacBlock{6, buffer.Bytes()}), nil
	})
}

func (a *App) editFLAC(w http.ResponseWriter, r *http.Request, operation string, edit func([]flacBlock) ([]flacBlock, error)) {
	id, ok := pathID(w, r, "id")
	if !ok {
		return
	}
	a.mutations.Lock()
	defer a.mutations.Unlock()
	user := actor(r).ID
	t, err := a.findTrack(r.Context(), user, id)
	if err != nil {
		a.failure(w, err)
		return
	}
	if !a.canLibrary(r.Context(), user, t.LibraryID, true) {
		jsonError(w, 403, "library writes denied")
		return
	}
	if !strings.EqualFold(filepath.Ext(t.Path), ".flac") {
		jsonError(w, 415, "embedded editing currently supports FLAC")
		return
	}
	root := a.libraryAt(t.LibraryID).root
	source, err := a.openFile(t.LibraryID, t.Path)
	if err != nil {
		a.fileError(w, err)
		return
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil {
		a.fileError(w, err)
		return
	}
	blocks, err := readFLACMetadata(source)
	if err == nil {
		blocks, err = edit(blocks)
	}
	if err != nil {
		a.fileError(w, err)
		return
	}
	name, output, err := stage(root)
	if err != nil {
		a.fileError(w, err)
		return
	}
	defer root.Remove(name)
	err = writeFLAC(output, contextReader{r.Context(), source}, blocks)
	if err == nil {
		err = output.Chmod(info.Mode().Perm())
	}
	if err == nil {
		err = output.Sync()
	}
	err = errors.Join(err, output.Close(), source.Close())
	if err != nil {
		a.fileError(w, err)
		return
	}
	target := filepath.FromSlash(t.Path)
	current, err := root.Lstat(target)
	if err != nil {
		a.fileError(w, err)
		return
	}
	if !sameSnapshot(info, current) {
		jsonError(w, 409, "audio file changed during editing")
		return
	}
	if err = root.Rename(name, target); err != nil {
		a.fileError(w, err)
		return
	}
	// Ensure that even equal-size tag edits on coarse filesystems are reindexed.
	_, _ = a.db.Exec("UPDATE tracks SET mtime=0 WHERE id=?", id)
	a.changed(r.Context(), user, operation, t.Path)
	w.WriteHeader(204)
}
