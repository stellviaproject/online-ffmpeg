package convert

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type Status string

const (
	StatusQueued     Status = "queued"
	StatusProcessing Status = "processing"
	StatusCompleted  Status = "completed"
	StatusFailed     Status = "failed"
	StatusCanceled   Status = "canceled"
)

type Options struct {
	CRF             int    `json:"crf"`
	Preset          string `json:"preset"`
	VideoCodec      string `json:"video_codec"`
	AudioCodec      string `json:"audio_codec"`
	AudioBitrate    string `json:"audio_bitrate"`
	AudioSampleRate string `json:"audio_sample_rate"`
	AudioChannels   string `json:"audio_channels"`
	Tune            string `json:"tune"`
	MaxHeight       int    `json:"max_height"`
}

func DefaultOptions() Options {
	// Mismo perfil por defecto que animix (anime 480p ligero).
	return Options{
		CRF:             26,
		Preset:          "slow",
		VideoCodec:      "libx264",
		AudioCodec:      "aac",
		AudioBitrate:    "64k",
		AudioSampleRate: "44100",
		AudioChannels:   "2",
		Tune:            "animation",
		MaxHeight:       480,
	}
}

type Job struct {
	ID         string    `json:"id"`
	Status     Status    `json:"status"`
	Progress   float64   `json:"progress"`
	Message    string    `json:"message"`
	InputName  string    `json:"input_name"`
	OutputName string    `json:"output_name,omitempty"`
	OutputPath string    `json:"-"`
	OutputSize int64     `json:"output_size_bytes,omitempty"`
	Error      string    `json:"error,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

type Manager struct {
	mu        sync.Mutex
	jobs      map[string]*Job
	queue     chan string
	slots     int
	workDir   string
	ffmpeg    string
	cancel    map[string]context.CancelFunc
	wg        sync.WaitGroup
}

func NewManager(workDir, ffmpeg string, slots int) *Manager {
	if slots <= 0 { slots = 4 }
	if ffmpeg == "" { ffmpeg = "ffmpeg" }
	_ = os.MkdirAll(workDir, 0o755)
	return &Manager{jobs: map[string]*Job{}, queue: make(chan string, 1000), slots: slots, workDir: workDir, ffmpeg: ffmpeg, cancel: map[string]context.CancelFunc{}}
}

func (m *Manager) Start(ctx context.Context) {
	for i := 0; i < m.slots; i++ {
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case id, ok := <-m.queue:
					if !ok { return }
					m.runJob(ctx, id)
				}
			}
		}()
	}
}

func (m *Manager) Slots() (total, busy, free int) {
	m.mu.Lock(); defer m.mu.Unlock()
	total = m.slots
	for _, j := range m.jobs {
		if j.Status == StatusProcessing { busy++ }
	}
	free = total - busy
	if free < 0 { free = 0 }
	return
}

func (m *Manager) CreateJob(inputPath, inputName string, opts Options) (*Job, error) {
	if inputPath == "" { return nil, fmt.Errorf("input path vacío") }
	id := uuid.NewString()
	outName := strings.TrimSuffix(inputName, filepath.Ext(inputName))
	if outName == "" { outName = "video" }
	outName = outName + ".converted.mp4"
	outPath := filepath.Join(m.workDir, id+"-"+outName)
	job := &Job{ID: id, Status: StatusQueued, Progress: 0, Message: "En cola de conversión remota", InputName: inputName, OutputName: outName, OutputPath: outPath, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	m.mu.Lock()
	m.jobs[id] = job
	m.mu.Unlock()
	// store options+input by encoding into a sidecar struct via map; simpler: stash on disk meta
	meta := jobMeta{InputPath: inputPath, Options: opts}
	if err := meta.save(filepath.Join(m.workDir, id+".meta.json")); err != nil {
		return nil, err
	}
	m.queue <- id
	return m.copyJob(job), nil
}

func (m *Manager) Get(id string) (*Job, bool) {
	m.mu.Lock(); defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok { return nil, false }
	return m.copyJob(j), true
}

func (m *Manager) Cancel(id string) bool {
	m.mu.Lock()
	cancel := m.cancel[id]
	j := m.jobs[id]
	if j != nil && (j.Status == StatusQueued || j.Status == StatusProcessing) {
		j.Status = StatusCanceled
		j.Message = "Cancelado"
		j.UpdatedAt = time.Now()
	}
	m.mu.Unlock()
	if cancel != nil { cancel(); return true }
	return j != nil
}

func (m *Manager) Delete(id string) {
	m.mu.Lock()
	j := m.jobs[id]
	delete(m.jobs, id)
	cancel := m.cancel[id]
	delete(m.cancel, id)
	m.mu.Unlock()
	if cancel != nil { cancel() }
	if j != nil {
		_ = os.Remove(j.OutputPath)
		_ = os.Remove(filepath.Join(m.workDir, id+".meta.json"))
		// input may be removed by runJob; best effort
	}
}

func (m *Manager) copyJob(j *Job) *Job { cp := *j; return &cp }

func (m *Manager) update(id string, fn func(*Job)) {
	m.mu.Lock(); defer m.mu.Unlock()
	if j, ok := m.jobs[id]; ok { fn(j); j.UpdatedAt = time.Now() }
}

func (m *Manager) runJob(parent context.Context, id string) {
	m.mu.Lock()
	j := m.jobs[id]
	if j == nil || j.Status == StatusCanceled {
		m.mu.Unlock()
		metaPath := filepath.Join(m.workDir, id+".meta.json")
		if meta, err := loadMeta(metaPath); err == nil { _ = os.Remove(meta.InputPath) }
		_ = os.Remove(metaPath)
		return
	}
	ctx, cancel := context.WithCancel(parent)
	m.cancel[id] = cancel
	j.Status = StatusProcessing
	j.Message = "Convirtiendo video en servidor remoto..."
	j.Progress = 1
	j.UpdatedAt = time.Now()
	metaPath := filepath.Join(m.workDir, id+".meta.json")
	outPath := j.OutputPath
	inputName := j.InputName
	m.mu.Unlock()
	defer func() {
		cancel()
		m.mu.Lock(); delete(m.cancel, id); m.mu.Unlock()
	}()

	meta, err := loadMeta(metaPath)
	if err != nil { m.fail(id, err); return }
	inputPath := meta.InputPath
	opts := meta.Options
	if opts.CRF <= 0 { opts = DefaultOptions() }
	if opts.Preset == "" { opts.Preset = "slow" }
	if opts.VideoCodec == "" { opts.VideoCodec = "libx264" }
	if opts.AudioCodec == "" { opts.AudioCodec = "aac" }
	if opts.AudioBitrate == "" { opts.AudioBitrate = "64k" }
	if opts.AudioSampleRate == "" { opts.AudioSampleRate = "44100" }
	if opts.AudioChannels == "" { opts.AudioChannels = "2" }

	// probe duration
	dur, _ := probeDuration(ctx, m.ffmpeg, inputPath)
	// Construcción de args alineada con animix para mismo resultado.
	args := []string{"-y", "-i", inputPath, "-map", "0:v:0", "-map", "0:a?", "-c:v", opts.VideoCodec, "-crf", strconv.Itoa(opts.CRF), "-preset", opts.Preset}
	if opts.Tune != "" && (opts.VideoCodec == "libx264" || opts.VideoCodec == "libx265") {
		args = append(args, "-tune", opts.Tune)
	}
	if opts.MaxHeight > 0 {
		args = append(args, "-vf", fmt.Sprintf("scale=-2:'min(%d,ih)'", opts.MaxHeight))
	}
	args = append(args, "-pix_fmt", "yuv420p", "-c:a", opts.AudioCodec)
	if strings.ToLower(opts.AudioCodec) != "copy" {
		args = append(args, "-b:a", opts.AudioBitrate)
		if opts.AudioSampleRate != "" {
			args = append(args, "-ar", opts.AudioSampleRate)
		}
		if opts.AudioChannels != "" {
			args = append(args, "-ac", opts.AudioChannels)
		}
	}
	args = append(args, "-c:s", "mov_text", "-movflags", "+faststart", "-progress", "pipe:1", "-nostats", outPath)

	cmd := exec.CommandContext(ctx, m.ffmpeg, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil { m.fail(id, err); return }
	var stderrBuf strings.Builder
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil { m.fail(id, fmt.Errorf("ffmpeg start: %w (%s)", err, stderrBuf.String())); return }

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var lastOut float64
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" { continue }
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 { continue }
		k, v := parts[0], parts[1]
		switch k {
		case "out_time_ms":
			ms, _ := strconv.ParseFloat(v, 64)
			if dur > 0 {
				p := (ms / 1000000.0) / dur * 100
				if p < 0 { p = 0 }
				if p > 99 { p = 99 }
				if p-lastOut >= 0.5 || p >= 99 {
					lastOut = p
					m.update(id, func(j *Job) { j.Progress = p; j.Message = fmt.Sprintf("Convirtiendo en servidor remoto... %.1f%%", p) })
				}
			}
		case "progress":
			if v == "end" {
				m.update(id, func(j *Job) { j.Progress = 99; j.Message = "Finalizando conversión remota..." })
			}
		}
	}
	waitErr := cmd.Wait()
	_ = os.Remove(inputPath)
	_ = os.Remove(metaPath)
	if waitErr != nil {
		if ctx.Err() != nil {
			m.update(id, func(j *Job) { j.Status = StatusCanceled; j.Message = "Cancelado"; j.Error = ctx.Err().Error() })
			_ = os.Remove(outPath)
			return
		}
		m.fail(id, fmt.Errorf("ffmpeg: %w (%s)", waitErr, strings.TrimSpace(stderrBuf.String())))
		_ = os.Remove(outPath)
		return
	}
	st, err := os.Stat(outPath)
	if err != nil { m.fail(id, fmt.Errorf("salida no encontrada: %w", err)); return }
	m.update(id, func(j *Job) {
		j.Status = StatusCompleted
		j.Progress = 100
		j.Message = fmt.Sprintf("Conversión remota completada (%s)", inputName)
		j.OutputSize = st.Size()
	})
}

func (m *Manager) fail(id string, err error) {
	m.update(id, func(j *Job) { j.Status = StatusFailed; j.Progress = 0; j.Message = "Falló la conversión remota"; j.Error = err.Error() })
}

func probeDuration(ctx context.Context, ffmpeg, input string) (float64, error) {
	// ffprobe is usually next to ffmpeg; try ffprobe, else fallback
	ffprobe := "ffprobe"
	if strings.Contains(strings.ToLower(ffmpeg), "ffmpeg") {
		cand := strings.Replace(ffmpeg, "ffmpeg", "ffprobe", 1)
		if cand != "" { ffprobe = cand }
	}
	cmd := exec.CommandContext(ctx, ffprobe, "-v", "error", "-show_entries", "format=duration", "-of", "default=noprint_wrappers=1:nokey=1", input)
	out, err := cmd.Output()
	if err != nil { return 0, err }
	s := strings.TrimSpace(string(out))
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 { return 0, fmt.Errorf("duración inválida") }
	return v, nil
}
