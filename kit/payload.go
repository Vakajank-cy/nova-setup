// Package kit is the part of Nova Setup that works the same everywhere: the installer file
// format (setup program + the app's files as a zip + settings) and unpacking.
package kit

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// Config describes the app inside an installer.
type Config struct {
	ID            string     `json:"id"`        // registry key name, e.g. "com.vakajank.recall"
	Name          string     `json:"name"`      // "Recall"
	Version       string     `json:"version"`   // "1.0.2"
	Exe           string     `json:"exe"`       // main program inside the folder, e.g. "Recall.exe"
	Publisher     string     `json:"publisher"` // shown in Windows "Installed apps"
	Description   string     `json:"description"`
	DescriptionLT string     `json:"descriptionLt,omitempty"`
	DescriptionRU string     `json:"descriptionRu,omitempty"`
	Accent        string     `json:"accent"`  // main colour, e.g. "#7c5cff"
	Accent2       string     `json:"accent2"` // second colour of the gradient
	URL           string     `json:"url,omitempty"`
	Icon          string     `json:"icon,omitempty"`      // PNG as a data: URL, shown in the window
	License       string     `json:"license,omitempty"`   // license text
	DataDirs      []string   `json:"dataDirs,omitempty"`  // settings folders, e.g. "%APPDATA%\\Recall" (removed only if the user asks)
	OldNames      []string   `json:"oldNames,omitempty"`  // names of earlier installers to replace
	FileTypes     []FileType `json:"fileTypes,omitempty"` // documents the app opens, e.g. .cadenza
	Size          int64      `json:"size"`                // unpacked size in bytes
	Files         int        `json:"files"`
}

// FileType is a document type the app opens when double-clicked.
type FileType struct {
	Ext  string `json:"ext"`  // ".cadenza"
	Name string `json:"name"` // "Cadenza Song"
}

// The installer ends with: [setup program][zip][config json][footer].
// The footer is 24 bytes: magic, zip length, config length. A code signature may be added after it.
const magic = "NOVASET1"
const footerLen = 24

// Payload is what was found inside an installer.
type Payload struct {
	Config  Config
	StubLen int64 // length of the setup program alone (used for the uninstaller)
	zipOff  int64
	zipLen  int64
	file    *os.File
}

var ErrNoPayload = errors.New("this setup file has no app inside")

// Open finds the payload at the end of an installer file.
func Open(path string) (*Payload, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	// the footer is at the end, or before a code signature (look back up to 1 MB)
	size := st.Size()
	look := int64(1 << 20)
	if look > size {
		look = size
	}
	tail := make([]byte, look)
	if _, err := f.ReadAt(tail, size-look); err != nil {
		f.Close()
		return nil, err
	}
	i := bytes.LastIndex(tail, []byte(magic))
	if i < 0 || int64(len(tail)-i) < footerLen {
		f.Close()
		return nil, ErrNoPayload
	}
	footerAt := size - look + int64(i)
	zipLen := int64(binary.LittleEndian.Uint64(tail[i+8:]))
	cfgLen := int64(binary.LittleEndian.Uint64(tail[i+16:]))
	cfgAt := footerAt - cfgLen
	zipAt := cfgAt - zipLen
	if zipLen <= 0 || cfgLen <= 0 || zipAt < 0 || cfgLen > 8<<20 {
		f.Close()
		return nil, ErrNoPayload
	}
	cb := make([]byte, cfgLen)
	if _, err := f.ReadAt(cb, cfgAt); err != nil {
		f.Close()
		return nil, err
	}
	p := &Payload{StubLen: zipAt, zipOff: zipAt, zipLen: zipLen, file: f}
	if err := json.Unmarshal(cb, &p.Config); err != nil {
		f.Close()
		return nil, fmt.Errorf("bad setup settings: %w", err)
	}
	return p, nil
}

func (p *Payload) Close() error { return p.file.Close() }

// CopyStub writes the setup program alone (without the app) – this becomes the uninstaller.
func (p *Payload) CopyStub(to string) error {
	out, err := os.Create(to)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, io.NewSectionReader(p.file, 0, p.StubLen)); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

// Extract unpacks the app into dir. progress gets the bytes written so far.
func (p *Payload) Extract(dir string, progress func(done, total int64)) error {
	zr, err := zip.NewReader(io.NewSectionReader(p.file, p.zipOff, p.zipLen), p.zipLen)
	if err != nil {
		return fmt.Errorf("the app inside is damaged: %w", err)
	}
	return extract(zr, dir, p.Config.Size, progress)
}

func extract(zr *zip.Reader, dir string, total int64, progress func(done, total int64)) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if total <= 0 {
		for _, f := range zr.File {
			total += int64(f.UncompressedSize64)
		}
	}
	var done int64
	buf := make([]byte, 256<<10)
	for _, f := range zr.File {
		name := filepath.FromSlash(f.Name)
		target := filepath.Join(abs, name)
		// never write outside the install folder
		if !strings.HasPrefix(target, abs+string(os.PathSeparator)) {
			return fmt.Errorf("bad file name in package: %s", f.Name)
		}
		if f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/") {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		mode := f.Mode().Perm() | 0o600
		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			rc.Close()
			return err
		}
		for {
			n, rerr := rc.Read(buf)
			if n > 0 {
				if _, werr := out.Write(buf[:n]); werr != nil {
					rc.Close()
					out.Close()
					return werr
				}
				done += int64(n)
				if progress != nil {
					progress(done, total)
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				rc.Close()
				out.Close()
				return rerr
			}
		}
		rc.Close()
		if err := out.Close(); err != nil {
			return err
		}
	}
	return nil
}

// Build writes an installer: stub + zip of dir + config.
func Build(stubPath, dir string, cfg Config, out string) error {
	stub, err := os.ReadFile(stubPath)
	if err != nil {
		return err
	}
	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	zw.RegisterCompressor(zip.Deflate, func(w io.Writer) (io.WriteCloser, error) { return flate.NewWriter(w, flate.BestCompression) })
	cfg.Size, cfg.Files = 0, 0
	err = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "." {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name = filepath.ToSlash(rel)
		if d.IsDir() {
			h.Name += "/"
			_, err = zw.CreateHeader(h)
			return err
		}
		h.Method = zip.Deflate
		w, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		n, err := io.Copy(w, f)
		cfg.Size += n
		cfg.Files++
		return err
	})
	if err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	if cfg.Files == 0 {
		return errors.New("the app folder is empty")
	}
	if cfg.Exe != "" {
		if _, err := os.Stat(filepath.Join(dir, cfg.Exe)); err != nil {
			return fmt.Errorf("main program %q not found in %s", cfg.Exe, dir)
		}
	}
	cb, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	foot := make([]byte, footerLen)
	copy(foot, magic)
	binary.LittleEndian.PutUint64(foot[8:], uint64(zbuf.Len()))
	binary.LittleEndian.PutUint64(foot[16:], uint64(len(cb)))
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	for _, b := range [][]byte{stub, zbuf.Bytes(), cb, foot} {
		if _, err := f.Write(b); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}
