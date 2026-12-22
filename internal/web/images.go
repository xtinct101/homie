package web

import (
	"bytes"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"strings"

	"homie/internal/agent"
)

// Keep the larger request limit local to the two chat endpoints.
type chatInput struct {
	Runtime string
	Text    string
	About   string
	Model   string
	Effort  string
	Mode    string
	Images  [][]byte
}

func readChat(w http.ResponseWriter, r *http.Request, in *chatInput) bool {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 12<<20))
	if err != nil {
		jsonErr(w, http.StatusRequestEntityTooLarge, errors.New("message too large, try fewer or smaller images"))
		return false
	}
	if json.Unmarshal(body, in) != nil {
		jsonErr(w, http.StatusBadRequest, errors.New("invalid chat message or image encoding"))
		return false
	}
	in.Text = strings.TrimSpace(in.Text)
	if len(in.Text)+len(in.About)+len(in.Mode)+len(in.Effort)+len(in.Model)+len(in.Runtime) > 1<<20 || len(in.Images) > 4 {
		jsonErr(w, http.StatusBadRequest, errors.New("send up to four images and 1 MiB of text per message"))
		return false
	}
	for _, data := range in.Images {
		info, kind, err := image.DecodeConfig(bytes.NewReader(data))
		if err != nil || (kind != "png" && kind != "jpeg") || len(data) > 2<<20 || info.Width > 2048 || info.Height > 2048 {
			jsonErr(w, http.StatusBadRequest, errors.New("expected a PNG or JPEG up to 2048 pixels per side and 2 MiB"))
			return false
		}
		if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
			jsonErr(w, http.StatusBadRequest, errors.New("cannot read the attached image"))
			return false
		}
	}
	return true
}

func (s *Server) sendChat(id string, in chatInput) error {
	if len(in.Images) == 0 {
		return s.Agents.Send(id, in.Text, false)
	}
	images, err := s.Store.SaveImages(id, in.Images)
	if err != nil {
		return errors.New("could not save images in this conversation")
	}
	if err = s.Agents.SendMessage(id, agent.Message{Text: in.Text, Images: images}); err != nil {
		s.Store.RemoveImages(id, images)
	}
	return err
}

func (s *Server) chatImage(w http.ResponseWriter, r *http.Request) {
	data, err := s.Store.Image(r.PathValue("id"), r.PathValue("image"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("Content-Type", http.DetectContentType(data))
	w.Write(data)
}
