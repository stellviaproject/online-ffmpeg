# online-ffmpeg

Servidor remoto de conversión de video (FFmpeg) usado por `animix-tds`.

## API
- `GET /health` -> estado y slots (`slots_total`, `slots_busy`, `slots_free`)
- `POST /convert` (multipart form, campo `file`) -> crea trabajo de conversión. Campos opcionales: `crf`, `preset`, `video_codec`, `audio_codec`, `audio_bitrate`, `max_height`.
- `GET /convert/{id}` -> estado/progreso
- `GET /convert/{id}/download` -> descarga el MP4 convertido
- `DELETE /convert/{id}` -> cancela

## Ejecución local
```bash
go run ./cmd/server
# PORT=8090 CONVERT_SLOTS=4 FFMPEG_PATH=ffmpeg
```

## GitHub Actions
El workflow `.github/workflows/run-server.yml` instala FFmpeg, compila el servidor, levanta cloudflared y publica la URL pública en un commit status `online-ffmpeg-run-<run_id>`.
