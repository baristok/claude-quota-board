# claude-quota-board

Self-hosted dashboard that shows the **5-hour session** and **weekly** limits of several Claude (Pro / Max) subscriptions on one page, and tells you which account to use right now.

- Sign-in and session renewal are done by the **official Claude Code CLI** bundled in the image, each account in its own isolated config directory. The dashboard itself only reads usage.
- Connect an account by signing in with a link: open it, sign in, paste the code. No local CLI, no copying credential files.
- Polls every 5 minutes. It never sends a prompt to a model, so it doesn't spend your quota.
- Light at rest: ≈ 10 MB RAM. Claude Code only runs while you sign in or a session is renewed (a few times a day, ~130 MB for ~15 s). The image is ≈ 230 MB compressed because of the Claude Code binary.
- Five built-in looks: gauge, dial, terminal, timeline and widgets. All work on phones.
- Deploys to Coolify, Dokploy or plain Docker Compose from the prebuilt image.

> **Unofficial.** This project is not affiliated with Anthropic. It reads the same undocumented usage endpoint that Claude Code's `/usage` command uses, so it may break without notice. Make sure your use complies with Anthropic's terms.

[Türkçe açıklama aşağıda](#türkçe)

## Deploy

### Coolify

1. **+ New → Public Repository** → `https://github.com/baristok/claude-quota-board`, build pack **Docker Compose**.
2. Coolify generates the domain (`SERVICE_FQDN_QUOTABOARD`) and the dashboard password (`SERVICE_PASSWORD_QUOTABOARD`). Change the domain if you like.
3. Deploy, open the domain, sign in as `admin` with the generated password.

### Docker Compose

```sh
curl -O https://raw.githubusercontent.com/baristok/claude-quota-board/main/docker-compose.yaml
# remove the SERVICE_FQDN line, uncomment "ports", then:
SERVICE_PASSWORD_QUOTABOARD='a-long-random-password' docker compose up -d
```

### Docker

```sh
docker run -d --name quota -p 127.0.0.1:8080:8080 -v quota-data:/data \
  -e BASIC_AUTH_PASSWORD='a-long-random-password' ghcr.io/baristok/claude-quota-board:latest
```

## Connect an account

1. **Hesap bağla** (connect account) → **Giriş sayfasını aç** (open sign-in page).
2. Sign in to Claude with that account. Use a private window if your browser is signed in to a different account.
3. Paste the code Anthropic shows you back into the dashboard.

Behind the scenes the dashboard runs `claude auth login` in a fresh `CLAUDE_CONFIG_DIR`, hands you its sign-in link and passes your code to it. When a token is about to expire, it runs `claude -p /usage` for that account, which makes Claude Code renew the session itself; no model call is made.

Signing in again with the same email refreshes that account instead of adding a new one. If a session is revoked, the account row shows a **reconnect** button.

## Configuration

| Variable | Description |
|---|---|
| `BASIC_AUTH_PASSWORD` | Dashboard password, at least 12 characters. |
| `BASIC_AUTH_USER` | Dashboard user name, default `admin`. |
| `CF_ACCESS_TEAM_DOMAIN`, `CF_ACCESS_AUD` | Use Cloudflare Access instead of a password. The app verifies the Access JWT itself. |
| `POLL_MINUTES` | Polling interval, default `5`. |
| `TZ` | Time zone for reset times, default `Europe/Istanbul`. |
| `CLAUDE_BIN` | Path to the Claude Code binary, default `claude` (bundled in the image). |
| `CLAUDE_LOGIN_PTY` | Run the sign-in inside a pseudo-terminal via `script`, default `1`. |
| `CLAUDE_UA` | User-Agent for usage requests. Default: `claude-code/<bundled version>`. |
| `INSECURE_NO_AUTH=1` | Disable authentication. Local testing only. |

One of the authentication options is required. The app refuses to start without one.

Account names live in `/data/accounts.json`; each account's Claude Code session lives in `/data/accounts/<id>/` (mode 0700). Keep that volume private: it grants access to your Claude accounts.

To pin the bundled Claude Code version, build with `--build-arg CLAUDE_CODE_VERSION=2.1.334`.

## Development

```sh
docker run --rm -v "$PWD:/src" -w /src golang:1-alpine go test ./...
docker build -t claude-quota-board . && docker run --rm -p 8080:8080 -e INSECURE_NO_AUTH=1 claude-quota-board
```

---

## Türkçe

Birden çok Claude aboneliğinin **5 saatlik** ve **haftalık** limitlerini tek sayfada gösteren, kendi sunucunda çalışan pano. "Şu an hangi hesabı kullanayım?" sorusunu cevaplar.

- Giriş ve oturum yenilemeyi imajdaki **resmi Claude Code** yapar, her hesap kendi izole klasöründe. Pano yalnızca limitleri okur.
- Hesap linkle bağlanır: linki aç, giriş yap, çıkan kodu yapıştır.
- 5 dakikada bir limitleri okur. Modele istek göndermez, kotandan harcamaz.
- Boşta yaklaşık 10 MB RAM. Claude Code yalnızca giriş ve oturum yenilemede birkaç saniye çalışır (~130 MB). İmaj sıkıştırılmış ~230 MB.
- Beş görünüm: gösterge, kadran, terminal, zaman çizelgesi, widget. Hepsi telefona uyumlu.

**Coolify'da kurulum:** + New → Public Repository → bu repo, build pack **Docker Compose**. Domain ve şifre otomatik üretilir. Deploy edip `admin` kullanıcısı ve üretilen şifreyle gir.

> **Resmi değildir.** Anthropic ile bağlantısı yoktur. Claude Code'un `/usage` komutunun kullandığı belgelenmemiş endpoint'i okur, haber verilmeden bozulabilir. Kullanımının Anthropic'in koşullarına uygun olduğundan emin ol.

## License

MIT
