# online-ffmpeg

Servidor remoto de conversión de video con FFmpeg para `animix-tds`. Pensado para ejecutarse en un runner de GitHub Actions expuesto mediante un túnel de Cloudflare (`cloudflared`), de modo que el servidor de descarga no consuma CPU local convirtiendo video.

## Características

- Hasta **4 conversiones simultáneas** por defecto (`CONVERT_SLOTS=4`); trabajos extra esperan en cola.
- Progreso real de FFmpeg vía `-progress pipe:1` (0–100 %) reportado por API.
- Cancelación de trabajos en cola o en ejecución.
- Limpieza automática de temporales al terminar y borrado del resultado en disco cuando el cliente lo descarga y llama a `DELETE`.

## API

| Método | Ruta | Descripción |
|---|---|---|
| `GET` | `/health` | `{ "status": "ok", "slots_total": 4, "slots_busy": 0, "slots_free": 4 }` |
| `POST` | `/convert` | Multipart con campo `file` (video). Devuelve `202` con el job creado. |
| `GET` | `/convert/{id}` | Estado: `queued`, `processing`, `completed`, `failed`, `canceled`; incluye `progress`, `message`, `error`, `output_name`. |
| `GET` | `/convert/{id}/download` | Descarga el MP4 convertido (sólo si `status == completed`). |
| `DELETE` | `/convert/{id}` | Cancela si está en cola/procesando; si ya terminó, borra sus archivos y lo elimina de memoria. |

### Campos opcionales de `POST /convert`

- `crf` (default `20`)
- `preset` (default `veryfast`)
- `video_codec` (default `libx264`)
- `audio_codec` (default `aac`, o `copy`)
- `audio_bitrate` (default `128k`)
- `max_height` (opcional; si > 0 escala manteniendo proporción, p.ej. `360`, `720`)

## Ejecución local

```bash
go run ./cmd/server
# Variables opcionales:
#   PORT=8090
#   CONVERT_SLOTS=4
#   FFMPEG_PATH=ffmpeg   (se busca ffprobe junto a ffmpeg)
#   WORK_DIR=data/jobs
```

Requiere `ffmpeg` y `ffprobe` instalados.

## Uso en GitHub Actions

El workflow `.github/workflows/run-server.yml` (`workflow_dispatch`):

1. Instala `ffmpeg` y `ffprobe` (`apt-get install -y ffmpeg`).
2. Compila el servidor en Go 1.23.
3. Descarga `cloudflared` y levanta túnel hacia `http://localhost:8090`.
4. Publica la URL pública en un commit status con contexto `online-ffmpeg-run-<GITHUB_RUN_ID>` (`target_url`) y en los logs como `ONLINE-FFMPEG URL: <url>`.
5. Mantiene vivo el servidor y el túnel (los reinicia si caen) hasta que se cancele el run (`gh run cancel <run_id>`) o alcance `timeout-minutes`.

> Recomendación: mantener el repositorio **público** para que los minutos de GitHub Actions en `ubuntu-latest` sean gratuitos e ilimitados (en repos privados consumen la cuota mensual incluida).

## Integración con `animix-tds`

Configurar en `animix-tds` (Configuración o menú de avatar → *Servidor conversión (GitHub)*):

- Repositorio: `owner/online-ffmpeg`
- Workflow: `run-server.yml`
- Rama: `main`
- Token de GitHub (si `gh` no tiene sesión iniciada en la máquina/contenedor): permisos `repo` y `workflow` (o fine-grained con Actions read/write, Contents read, Commit statuses write).
