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

## Setting up on a new server

What lives where once it is running:

| What | Where on the server |
|---|---|
| Program | `/usr/local/bin/upload-service` |
| Settings | `/etc/upload-service/env` |
| Uploaded files | `/var/lib/upload-service/uploads/` |
| Service definition | `/etc/systemd/system/upload-service.service` |
| Public routing | the site's block in `/etc/caddy/Caddyfile` |

**You need:** an Ubuntu server with Caddy installed and sudo rights, a domain
whose DNS points to it, and on your own machine this repo plus Go 1.23+
(`sudo snap install go --classic`).

Steps marked **[local]** run in this repo on your machine, **[server]** on the server.

**1. [local] Point the deploy script at the server and copy the setup files**

Put the new server in `.env.local` (not committed):

```
SSH_USER=youruser
SSH_HOST=new.server.address
```

```sh
scp -r deploy youruser@new.server.address:/tmp/upload-deploy
```

**2. [server] Create the user, settings and service**

```sh
sudo useradd --system --no-create-home --shell /usr/sbin/nologin upload-service
sudo mkdir -p /etc/upload-service /var/lib/upload-service/uploads
sudo cp /tmp/upload-deploy/env.example /etc/upload-service/env
sudo chmod 600 /etc/upload-service/env
sudo cp /tmp/upload-deploy/upload-service.service /etc/systemd/system/
sudo systemctl daemon-reload
```

Edit the settings (`sudo nano /etc/upload-service/env`). At minimum set
`PUBLIC_BASE_URL` to the public address, e.g. `https://upload.example.com`.
If port 8080 is taken (`sudo ss -ltnp | grep ':8080 '` prints something),
change `LISTEN_ADDR` and use the same port in step 5.

**3. [server] Only when moving from an old server: copy the files**

Skip this on a fresh install. Run from your machine, replacing `old` and `new`
with the SSH addresses of the servers:

```sh
ssh old 'sudo tar czf - -C /var/lib/upload-service uploads' > uploads.tar.gz
scp uploads.tar.gz new:/tmp/
ssh -t new 'sudo tar xzf /tmp/uploads.tar.gz -C /var/lib/upload-service && rm /tmp/uploads.tar.gz'
```

Also copy the settings you changed on the old server
(`ssh -t old 'sudo cat /etc/upload-service/env'`) into the new
`/etc/upload-service/env`. Keep the same `PUBLIC_BASE_URL` so all existing file
links keep working.

If the old server is still the PHP version, its files are in the `uploads/`
folder next to `upload.php`: use that folder in the first command instead, and
see [Migrating from the PHP version](#migrating-from-the-php-version) first.

**Then, on fresh installs and moves alike [server]:**

```sh
sudo chown -R upload-service:upload-service /var/lib/upload-service
```

**4. [local] Build and install the program**

```sh
./deploy.sh
```

It runs the tests, builds the binary, copies it to the server and starts the
service; it asks for your sudo password on the server. Then make it start on boot
and check that it answers:

```sh
# [server]
sudo systemctl enable upload-service
curl http://127.0.0.1:8080/
echo test > /tmp/t.txt && curl -F file=@/tmp/t.txt http://127.0.0.1:8080/upload.php
```

**5. [server] Route the domain to the service**

Add the site to `/etc/caddy/Caddyfile` (if the server already has a block for
this domain, back up the file first and replace that block):

```
upload.example.com {
	request_body {
		max_size 30MB
	}
	reverse_proxy 127.0.0.1:8080
}
```

```sh
sudo caddy validate --config /etc/caddy/Caddyfile && sudo systemctl reload caddy
```

When moving servers, now change the domain's DNS record to the new server's IP.
Caddy fetches the HTTPS certificate on its own once DNS points to it.

**6. [local] Test the public address**

```sh
curl https://upload.example.com/
echo hi > t.txt && curl -F file=@t.txt https://upload.example.com/upload.php
```

**When moving:** if someone uploaded files to the old server after step 3,
repeat step 3 and the `chown` command (it only adds the new files). Once the new server
has worked for a while, stop the old one with
`sudo systemctl disable --now upload-service` and remove its Caddy block.

**If something goes wrong:** `journalctl -u upload-service -n 50` on the server
shows the service's log. When moving, pointing DNS back to the old server undoes
the move.

### Changing settings later

Edit `/etc/upload-service/env` and run `sudo systemctl restart upload-service`.
To update the program, run `./deploy.sh` again. Re-run it every few months
even without code changes, so the binary picks up Go security fixes;
`govulncheck ./...` tells you whether a known vulnerability affects the code.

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
