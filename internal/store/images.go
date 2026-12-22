package store

import (
	"encoding/hex"
	"os"
	"path/filepath"
)

// Only opaque IDs go into the conversation log. The image bytes stay in the
// private data directory, outside the agent's Git-backed lab notes.
type Image struct {
	ID   string
	Data []byte `json:"-"`
}

func (s *Store) SaveImages(id string, files [][]byte) ([]Image, error) {
	s.cmu.Lock()
	defer s.cmu.Unlock()
	if s.conv[id] == nil {
		return nil, os.ErrNotExist
	}
	dir := s.convPath(id, ".images")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	var saved []Image
	for _, data := range files {
		img := Image{ID: RandomHex(16), Data: data}
		saved = append(saved, img)
		if err := os.WriteFile(filepath.Join(dir, img.ID), data, 0600); err != nil {
			s.RemoveImages(id, saved)
			return nil, err
		}
	}
	return saved, nil
}

func (s *Store) RemoveImages(id string, images []Image) {
	for _, img := range images {
		os.Remove(filepath.Join(s.convPath(id, ".images"), filepath.Base(img.ID)))
	}
}

func (s *Store) Image(id, name string) ([]byte, error) {
	if len(name) != 32 || s.Conv(id) == nil {
		return nil, os.ErrNotExist
	}
	if _, err := hex.DecodeString(name); err != nil {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(s.convPath(id, ".images"), name))
}
