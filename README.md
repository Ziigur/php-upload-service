# Upload Service

A small service for uploading files to a server, intended for faster prototyping
of apps that need file uploads. Written in Go (standard library only), runs
behind Caddy as a systemd service.

It replaces the earlier PHP version and keeps the same API, so existing clients
and file URLs keep working.

## API

| Request | Response |
|---|---|
| `GET /` | `{"actions":[{"action":"upload","url":"<base>/upload.php","method":"POST"}]}` |
| `POST /upload.php` (also `/upload`), multipart field `file` | `200 {"url":"<base>/uploads/<name>"}` |
| `OPTIONS /upload.php` | `200`, CORS open to any origin |
| `GET /uploads/<name>` | the file |

Errors are plain text: `405 Use POST to upload files`, `400 No file uploaded`,
`401 Unauthorized`, `413 File too large`, `415 File type not allowed`,
`500 Storage limit reached`, `500 Failed to upload file`.

```sh
curl -F file=@photo.jpg https://upload.example.com/upload.php
# with UPLOAD_TOKEN set:
curl -H "Authorization: Bearer $TOKEN" -F file=@photo.jpg https://upload.example.com/upload.php
```

```js
const form = new FormData();
form.append("file", fileInput.files[0]);
const res = await fetch("https://upload.example.com/upload.php", { method: "POST", body: form });
const { url } = await res.json();
```

## Security

- Only extensions in `ALLOWED_EXTENSIONS` are accepted, and nothing in the
  uploads directory is ever executed.
- Stored names are random (128 bits); only the validated extension of the
  original name is kept.
- Files are served with a fixed `Content-Type`, `X-Content-Type-Options: nosniff`
  and `Content-Security-Policy: default-src 'none'; sandbox`.
- Returned URLs come from `PUBLIC_BASE_URL`, not the `Host` header.
- The storage limit is enforced while the upload streams in, so parallel
  uploads cannot exceed it.
- Optional bearer token (`UPLOAD_TOKEN`).

## Configuration

Environment variables; see [deploy/env.example](deploy/env.example).

| Variable | Default | |
|---|---|---|
| `PUBLIC_BASE_URL` | required | e.g. `https://upload.example.com` |
| `LISTEN_ADDR` | `127.0.0.1:$APP_PORT` or `127.0.0.1:8080` | |
| `UPLOAD_DIR` | `/var/lib/upload-service/uploads` | |
| `MAX_STORAGE` | `104857600` | total bytes |
| `MAX_FILE_SIZE` | `26214400` | bytes per file |
| `ALLOWED_EXTENSIONS` | `jpg,jpeg,png,gif,webp,avif,pdf,mp3,wav,ogg,mp4,webm,txt,csv,json,zip` | |
| `UPLOAD_TOKEN` | empty (no auth) | |

## Development

```sh
./start.sh          # reads .env and .env.local, listens on localhost:8000
go test -race ./...
```

## Server setup (once, Ubuntu)

Copy the `deploy/` directory to the server, then in it:

```sh
# 1. Service user and config
sudo useradd --system --no-create-home --shell /usr/sbin/nologin upload-service
sudo mkdir -p /etc/upload-service
sudo cp env.example /etc/upload-service/env      # then edit it
sudo chmod 600 /etc/upload-service/env

# 2. systemd unit
sudo cp upload-service.service /etc/systemd/system/
sudo systemctl daemon-reload
```

Then run `./deploy.sh` from your machine (needs `SSH_USER` and `SSH_HOST` in
`.env.local`). It runs the tests, builds the binary, copies it to
`/usr/local/bin/upload-service` and restarts the service. On first install,
enable it with `sudo systemctl enable --now upload-service`.

Check it locally on the server before switching Caddy:

```sh
curl http://127.0.0.1:8080/
curl -F file=@test.png http://127.0.0.1:8080/upload.php
journalctl -u upload-service -f
```

Finally point the Caddy site at the service (see
[deploy/Caddyfile.example](deploy/Caddyfile.example)) and `sudo systemctl reload caddy`.

## Migrating from the PHP version

1. **Inspect the old uploads directory first.** The PHP version accepted any
   extension, so anyone could upload and run a `.php` file. List everything that
   is not an ordinary file type:

   ```sh
   find /path/to/old/uploads -type f ! -iregex '.*\.\(jpe?g\|png\|gif\|webp\|avif\|pdf\|mp3\|wav\|ogg\|mp4\|webm\|txt\|csv\|json\|zip\)$' -ls
   ```

   Any `.php`, `.phtml`, `.phar` or similar file means the server may have been
   compromised: check the web server logs for requests to it, and review the
   system (cron jobs, users, SSH keys) before trusting it.
2. Copy the files you keep:

   ```sh
   sudo mkdir -p /var/lib/upload-service/uploads
   sudo cp -a /path/to/old/uploads/. /var/lib/upload-service/uploads/
   sudo chown -R upload-service:upload-service /var/lib/upload-service
   ```

   Old URLs (`/uploads/<13 hex>.<ext>`) keep working if the extension is allowed.
3. Switch Caddy, then remove the old PHP files and any `.env` from the web root.
   If nothing else uses PHP-FPM, uninstall it.
