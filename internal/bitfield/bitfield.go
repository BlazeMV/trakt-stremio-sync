package bitfield

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type Field struct {
	AnchorVideo  string
	AnchorLength int
	Values       []byte
}

func Parse(s string) (Field, error) {
	parts := strings.Split(s, ":")
	if len(parts) < 3 {
		return Field{}, errors.New("bitfield: not enough components")
	}
	encoded := parts[len(parts)-1]
	length, err := strconv.Atoi(parts[len(parts)-2])
	if err != nil {
		return Field{}, fmt.Errorf("bitfield: length: %w", err)
	}
	compressed, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return Field{}, fmt.Errorf("bitfield: base64: %w", err)
	}
	r, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return Field{}, fmt.Errorf("bitfield: zlib: %w", err)
	}
	values, err := io.ReadAll(r)
	if err != nil {
		return Field{}, fmt.Errorf("bitfield: zlib: %w", err)
	}
	return Field{
		AnchorVideo:  strings.Join(parts[:len(parts)-2], ":"),
		AnchorLength: length,
		Values:       values,
	}, nil
}

func (f Field) String() string {
	var buf bytes.Buffer
	w, _ := zlib.NewWriterLevel(&buf, 6)
	w.Write(f.Values)
	w.Close()
	return fmt.Sprintf("%s:%d:%s", f.AnchorVideo, f.AnchorLength, base64.StdEncoding.EncodeToString(buf.Bytes()))
}

type Watched struct {
	ids    []string
	pos    map[string]int
	values []byte
}

func New(videoIDs []string) Watched {
	return newWithValues(videoIDs, nil)
}

func newWithValues(videoIDs []string, values []byte) Watched {
	need := (len(videoIDs) + 7) / 8
	v := make([]byte, max(need, len(values)))
	copy(v, values)
	pos := make(map[string]int, len(videoIDs))
	for i, id := range videoIDs {
		if _, seen := pos[id]; !seen {
			pos[id] = i
		}
	}
	return Watched{ids: videoIDs, pos: pos, values: v}
}

func FromField(f Field, videoIDs []string) Watched {
	anchor, ok := indexOf(videoIDs, f.AnchorVideo)
	if !ok {
		return New(videoIDs)
	}
	stored := newWithValues(videoIDs, f.Values)
	offset := f.AnchorLength - anchor - 1
	if offset == 0 {
		return stored
	}
	out := New(videoIDs)
	for i := range videoIDs {
		prev := i + offset
		if prev >= 0 && prev < len(videoIDs) {
			out.setIndex(i, stored.getIndex(prev))
		}
	}
	return out
}

func indexOf(ids []string, id string) (int, bool) {
	for i, v := range ids {
		if v == id {
			return i, true
		}
	}
	return 0, false
}

func (w Watched) getIndex(i int) bool {
	if i/8 >= len(w.values) {
		return false
	}
	return w.values[i/8]>>(i%8)&1 != 0
}

func (w *Watched) setIndex(i int, v bool) {
	for i/8 >= len(w.values) {
		w.values = append(w.values, 0)
	}
	if v {
		w.values[i/8] |= 1 << (i % 8)
	} else {
		w.values[i/8] &^= 1 << (i % 8)
	}
}

func (w Watched) Get(id string) bool {
	i, ok := w.pos[id]
	return ok && w.getIndex(i)
}

func (w *Watched) Set(id string, v bool) {
	if i, ok := w.pos[id]; ok {
		w.setIndex(i, v)
	}
}

func (w Watched) Ticked() []string {
	var out []string
	for i, id := range w.ids {
		if w.getIndex(i) {
			out = append(out, id)
		}
	}
	return out
}

func (w Watched) Field() Field {
	last := 0
	for i := len(w.ids) - 1; i >= 0; i-- {
		if w.getIndex(i) {
			last = i
			break
		}
	}
	anchor := "undefined"
	if last < len(w.ids) {
		anchor = w.ids[last]
	}
	return Field{AnchorVideo: anchor, AnchorLength: last + 1, Values: append([]byte(nil), w.values...)}
}
