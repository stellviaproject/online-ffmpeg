package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/stellviaproject/animix-tds/online-ffmpeg/internal/api"
	"github.com/stellviaproject/animix-tds/online-ffmpeg/internal/convert"
)

func main() {
	port := os.Getenv("PORT")
	if port == "" { port = "8090" }
	ffmpeg := os.Getenv("FFMPEG_PATH")
	if ffmpeg == "" { ffmpeg = "ffmpeg" }
	slots := 4
	if v := os.Getenv("CONVERT_SLOTS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 { slots = n }
	}
	workDir := os.Getenv("WORK_DIR")
	if workDir == "" { workDir = "data/jobs" }
	if err := os.MkdirAll(workDir, 0o755); err != nil { log.Fatal(err) }

	mgr := convert.NewManager(workDir, ffmpeg, slots)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	mgr.Start(ctx)

	srv := &http.Server{Addr: ":" + port, Handler: api.New(mgr, workDir).Routes(), ReadHeaderTimeout: 10 * time.Second}

	go func() {
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, os.Interrupt, syscall.SIGTERM)
		<-ch
		log.Println("shutting down...")
		cancel()
		shCtx, shCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer shCancel()
		_ = srv.Shutdown(shCtx)
	}()

	log.Printf("online-ffmpeg listening on :%s (slots=%d ffmpeg=%s)", port, slots, ffmpeg)
	if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed { log.Fatal(err) }
}
