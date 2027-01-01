package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/stellviaproject/animix-tds/online-ffmpeg/internal/convert"
)

type Server struct {
	mgr     *convert.Manager
	workDir string
}

func New(mgr *convert.Manager, workDir string) *Server { return &Server{mgr: mgr, workDir: workDir} }

func (s *Server) Routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/convert", s.handleConvert)
	mux.HandleFunc("/convert/", s.handleConvertByID)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" { http.NotFound(w, r); return }
		writeJSON(w, 200, map[string]any{"service": "online-ffmpeg", "status": "ok"})
	})
	return withLog(mux)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	total, busy, free := s.mgr.Slots()
	writeJSON(w, 200, map[string]any{"status": "ok", "slots_total": total, "slots_busy": busy, "slots_free": free, "time": time.Now().UTC().Format(time.RFC3339)})
}

func (s *Server) handleConvert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost { http.Error(w, "method not allowed", 405); return }
	// Streaming directo a disco con MultipartReader (no llamar a ParseMultipartForm antes, consume el body).
	mr, err := r.MultipartReader()
	if err != nil { writeJSON(w, 400, map[string]any{"error": "multipart requerido: " + err.Error()}); return }

	opts := convert.DefaultOptions()
	var inputPath, inputName string
	for {
		part, err := mr.NextPart()
		if err == io.EOF { break }
		if err != nil { writeJSON(w, 400, map[string]any{"error": err.Error()}); return }
		name := part.FormName()
		if name == "file" {
			inputName = filepath.Base(part.FileName())
			if inputName == "." || inputName == "/" || inputName == "" { inputName = "input.mp4" }
			tmp, err := os.CreateTemp(s.workDir, "upload-*"+filepath.Ext(inputName))
			if err != nil { writeJSON(w, 500, map[string]any{"error": err.Error()}); return }
			_, copyErr := io.Copy(tmp, part)
			closeErr := tmp.Close()
			part.Close()
			if copyErr != nil { _ = os.Remove(tmp.Name()); writeJSON(w, 500, map[string]any{"error": "error leyendo archivo: " + copyErr.Error()}); return }
			if closeErr != nil { _ = os.Remove(tmp.Name()); writeJSON(w, 500, map[string]any{"error": closeErr.Error()}); return }
			inputPath = tmp.Name()
			continue
		}
		// read small form fields
		b, _ := io.ReadAll(io.LimitReader(part, 1<<20))
		val := strings.TrimSpace(string(b))
		_ = part.Close()
		switch name {
		case "crf":
			if v, err := strconv.Atoi(val); err == nil { opts.CRF = v }
		case "preset":
			if val != "" { opts.Preset = val }
		case "video_codec":
			if val != "" { opts.VideoCodec = val }
		case "audio_codec":
			if val != "" { opts.AudioCodec = val }
		case "audio_bitrate":
			if val != "" { opts.AudioBitrate = val }
		case "audio_sample_rate":
			if val != "" { opts.AudioSampleRate = val }
		case "audio_channels":
			if val != "" { opts.AudioChannels = val }
		case "tune":
			if val != "" { opts.Tune = val }
		case "max_height":
			if v, err := strconv.Atoi(val); err == nil { opts.MaxHeight = v }
		}
	}
	if inputPath == "" { writeJSON(w, 400, map[string]any{"error": "falta archivo 'file'"}); return }
	job, err := s.mgr.CreateJob(inputPath, inputName, opts)
	if err != nil { _ = os.Remove(inputPath); writeJSON(w, 500, map[string]any{"error": err.Error()}); return }
	writeJSON(w, 202, job)
}

func (s *Server) handleConvertByID(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/convert/")
	rest = strings.Trim(rest, "/")
	if rest == "" { http.NotFound(w, r); return }
	parts := strings.Split(rest, "/")
	id := parts[0]
	if len(parts) == 2 && parts[1] == "download" {
		if r.Method != http.MethodGet { http.Error(w, "method not allowed", 405); return }
		s.handleDownload(w, r, id); return
	}
	if len(parts) != 1 { http.NotFound(w, r); return }

	switch r.Method {
	case http.MethodGet:
		job, ok := s.mgr.Get(id)
		if !ok { writeJSON(w, 404, map[string]any{"error": "job no encontrado"}); return }
		writeJSON(w, 200, job)
	case http.MethodDelete:
		job, ok := s.mgr.Get(id)
		if !ok { writeJSON(w, 404, map[string]any{"error": "job no encontrado"}); return }
		if job.Status == convert.StatusQueued || job.Status == convert.StatusProcessing {
			s.mgr.Cancel(id)
			writeJSON(w, 200, map[string]any{"ok": true, "canceled": true})
			return
		}
		s.mgr.Delete(id)
		writeJSON(w, 200, map[string]any{"ok": true, "deleted": true})
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request, id string) {
	job, ok := s.mgr.Get(id)
	if !ok { writeJSON(w, 404, map[string]any{"error": "job no encontrado"}); return }
	if job.Status != convert.StatusCompleted { writeJSON(w, 409, map[string]any{"error": "job no completado", "status": job.Status}); return }
	f, err := os.Open(job.OutputPath)
	if err != nil { writeJSON(w, 404, map[string]any{"error": "archivo no disponible"}); return }
	defer f.Close()
	st, _ := f.Stat()
	name := job.OutputName
	if name == "" { name = id + ".mp4" }
	w.Header().Set("Content-Type", "video/mp4")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	if st != nil { w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10)) }
	http.ServeContent(w, r, name, time.Now(), f)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func withLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		fmt.Printf("%s %s %s\n", r.Method, r.URL.Path, time.Since(start).Round(time.Millisecond))
	})
}
