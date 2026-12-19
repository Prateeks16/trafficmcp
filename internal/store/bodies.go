package store

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
)

const (
	SpillThreshold = 1 << 20
	DefaultMaxDisk = 4 << 30
)

// OpenBody opens the bytes that were kept, and returns their captured size.
// A session can expire between a lookup and opening its file.
func (s Session) OpenBody(request bool) (io.ReadCloser, int64, error) {
	body, file := s.ResponseBody, s.responseFile
	if request {
		body, file = s.RequestBody, s.requestFile
	}
	if file.path == "" {
		return io.NopCloser(bytes.NewReader(body)), int64(len(body)), nil
	}
	reader, err := openBodyFile(file.path)
	if err != nil {
		return nil, 0, err
	}
	return reader, file.size, nil
}

// BodyHeaders describes how to decode the stored bytes. Browser HAR files
// keep the original headers, even when they supply decoded UTF-8 data.
func (s Session) BodyHeaders(request bool) http.Header {
	header, decoded := s.ResponseHeader, s.ResponseDecoded
	if request {
		header, decoded = s.RequestHeader, s.RequestDecoded
	}
	if !decoded {
		return header
	}
	header = header.Clone()
	header.Del("Content-Encoding")
	if media, params, err := mime.ParseMediaType(header.Get("Content-Type")); err == nil && params["charset"] != "" {
		delete(params, "charset")
		header.Set("Content-Type", mime.FormatMediaType(media, params))
	}
	return header
}

// ReadBody reads at most limit bytes. A negative limit reads the whole body.
func (s Session) ReadBody(request bool, limit int64) ([]byte, error) {
	reader, _, err := s.OpenBody(request)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	var source io.Reader = reader
	if limit >= 0 {
		source = io.LimitReader(reader, limit)
	}
	return io.ReadAll(source)
}

type bodyFile struct {
	path string
	size int64
}

// Recording collects one body as it passes through the proxy. Its caller
// synchronizes writes with Finish, which transfers ownership to the session.
type Recording struct {
	store  *Store
	data   []byte
	file   *os.File
	size   int64
	failed bool
}

func (st *Store) Record() *Recording {
	return &Recording{store: st}
}

// Write keeps the stream flowing when capture runs out of disk space.
func (r *Recording) Write(data []byte) (int, error) {
	if r.failed {
		return len(data), nil
	}
	if r.file == nil && len(r.data)+len(data) <= SpillThreshold {
		r.data = append(r.data, data...)
		return len(data), nil
	}
	if r.store.dir == "" {
		r.data = append(r.data, data[:SpillThreshold-len(r.data)]...)
		return len(data), nil
	}
	if err := r.spill(data); err != nil {
		r.discard()
		r.failed = true
	}
	return len(data), nil
}

func (r *Recording) spill(data []byte) error {
	n := int64(len(r.data) + len(data))
	if !r.store.reserveDisk(n) {
		return errors.New("capture disk cap reached")
	}
	r.size += n
	if r.file == nil {
		file, err := r.store.createBodyFile()
		if err != nil {
			return err
		}
		r.file = file
		if _, err := file.Write(r.data); err != nil {
			return err
		}
		r.data = nil
	}
	_, err := r.file.Write(data)
	return err
}

func (r *Recording) discard() {
	if r.file != nil {
		r.store.closeBodyFile(r.file)
		os.Remove(r.file.Name())
		r.file = nil
	}
	r.store.mu.Lock()
	r.store.diskBytes -= r.size
	r.store.mu.Unlock()
	r.size = 0
	r.data = nil
}

// Finish attaches the recording to s. Add must be called once to give the
// store ownership of any files, even if capture kept only part of the body.
func (r *Recording) Finish(s *Session, request bool) {
	var file bodyFile
	if r.file != nil {
		if err := r.store.closeBodyFile(r.file); err != nil {
			r.discard()
		} else {
			file = bodyFile{r.file.Name(), r.size}
		}
	}
	if request {
		s.RequestBody, s.requestFile = r.data, file
	} else {
		s.ResponseBody, s.responseFile = r.data, file
	}
}

func (st *Store) createBodyFile() (*os.File, error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return nil, os.ErrClosed
	}
	file, err := os.CreateTemp(st.dir, "body-")
	if err == nil {
		st.writing[file] = struct{}{}
	}
	return file, err
}

func (st *Store) closeBodyFile(file *os.File) error {
	st.mu.Lock()
	defer st.mu.Unlock()
	delete(st.writing, file)
	return file.Close()
}

// AddImported stores an imported exchange using the same body limits as a
// captured exchange. The decoder hands over one entry at a time.
func (st *Store) AddImported(s Session) uint64 {
	if st.dir != "" {
		for _, request := range []bool{true, false} {
			data := s.ResponseBody
			if request {
				data = s.RequestBody
			}
			if len(data) > SpillThreshold {
				rec := st.Record()
				rec.Write(data)
				rec.Finish(&s, request)
			}
		}
	}
	s.Imported = true
	return st.Add(s)
}

// reserveDisk includes in-flight recordings so simultaneous downloads cannot
// fill the disk beyond the cap. Stored files can make room for new ones.
func (st *Store) reserveDisk(n int64) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed || n > st.maxDisk {
		return false
	}
	for st.diskBytes+n > st.maxDisk && len(st.sessions) > 0 {
		st.dropFirst()
	}
	if st.diskBytes+n > st.maxDisk {
		return false
	}
	st.diskBytes += n
	return true
}
