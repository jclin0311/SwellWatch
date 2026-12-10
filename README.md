# SwellWatch

A weekend surf planner in Go. Surfer picks a spot and the swell, wind and tide ranges they like; SwellWatch tells them every day, at the time they choose, whether the coming weekend is worth it, and alerts them when the forecast changes its mind.

![Saving settings on the website, then the confirmation and weekend report arriving in Telegram](images/web-demo.gif)

Claude (MCP)

![Using SwellWatch from Claude Desktop through the MCP tools, with Telegram alongside](images/chat-demo.gif)

## Features

- **Weekend plan**: every day at a time each user picks, in their own time zone (6 AM in the spot's zone by default), each user gets one of four verdicts for the coming weekend (this weekend from Monday to Saturday, next weekend on Sunday):
  | Saturday | Sunday | Message |
  | --- | --- | --- |
  | good | good | Go ahead with your weekend plans! |
  | not good | good | Consider moving your weekend plans to Sunday. |
  | good | not good | Consider moving your weekend plans to Saturday. |
  | not good | not good | Postpone your weekend plans |
- **Simple, explainable rule**: an hour is good only when swell, wind and tide are all inside the user's ranges; one value outside makes it not good. A day is good when at least one of its remaining daylight hours (sunrise to sunset) is good. The report lists every good window (each run of consecutive good hours, one per line when there are several), or for a bad day, the hour that came closest and which values missed.
- **Change alerts, triggered by new data**: every 3 hours `surfservice` re-fetches each spot and compares it with the cache. Only when a spot's data changed is the cache replaced and that spot's users re-checked; a user is notified only when their weekend verdict differs from what they were last told, so a steady forecast never spams anyone.
- **Redis caching per spot**: forecasts are cached by spot, not by user, so every surfer at a spot shares one fetch. Concurrent misses for the same spot are collapsed into a single API call with `singleflight`.
- **Reliable messaging with RabbitMQ**: durable queues, persistent messages, manual acks, one retry, then a dead-letter queue.
- **Sign-in with Google**: OpenID Connect with PKCE, handled by the Go backend; sessions live in an HttpOnly cookie and are stored hashed in MongoDB, and every API call acts only on the signed-in user.
- **Web app**: a React page to pick a spot, set ranges with a live preview of the weekend, choose the daily time and time zone, and read past reports.
- **Report history and hourly forecast API**: every report is stored for 30 days, and the hour-by-hour forecast, checked against any ranges, is available for charting and for previewing settings before saving them.

## Architecture

```mermaid
flowchart TB
  user(["Browser"])
  claude(["Claude Desktop / Claude Code"])

  subgraph edge["AWS edge"]
    cf["CloudFront<br/>HTTPS on *.cloudfront.net"]
    s3[("S3<br/>built React page")]
  end

  subgraph vpc["VPC, us-east-2 · ECS Fargate (ARM)"]
    alb["Internal ALB :80"]
    alert["surfalert :8081<br/>API · Google sign-in · daily schedule · alerts"]
    subgraph svctask["surfservice task"]
      svc["surfservice :8082<br/>fetch · refresh every 3h · reports"]
      redis[("Redis<br/>cache per spot")]
    end
    mq[["RabbitMQ :5672<br/>request · report · spot_update queues"]]
  end

  subgraph ext["External services"]
    atlas[("MongoDB Atlas<br/>accounts · sessions · users · reports")]
    google["Google<br/>OpenID Connect"]
    tg["Telegram Bot API"]
    wx["Open-Meteo marine + forecast<br/>NOAA tides"]
  end

  subgraph deploy["Deploy"]
    gha["GitHub Actions<br/>OIDC, no AWS keys"]
    ecr[("ECR<br/>images per commit")]
  end

  user -->|HTTPS| cf
  cf -->|"page routes → index.html"| s3
  cf -->|"/api/* · VPC origin · not cached"| alb
  alb --> alert
  alert -->|"forecast over HTTP<br/>Cloud Map DNS"| svc
  svc <--> redis
  svc -->|fetch| wx
  alert <-->|"publish / consume"| mq
  svc <-->|"publish / consume"| mq
  alert -->|TLS| atlas
  alert -->|"sign-in, verify ID token"| google
  alert -->|send reports| tg
  claude -.->|"MCP · streamable HTTP · local only"| alert
  gha -.->|push| ecr
  gha -.->|"new task definition"| alert
  gha -.->|"new task definition"| svc
  gha -.->|"upload page"| s3

  style edge fill:#e8f1fb,stroke:#5b8fd1
  style vpc fill:#fdf4dc,stroke:#d8a72c
  style svctask fill:#fff9ea,stroke:#d8a72c,stroke-dasharray:4 3
  style ext fill:#e6f4e3,stroke:#5ea152
  style deploy fill:#efe8f7,stroke:#8a6cc0
```

On AWS (above), CloudFront serves the page from S3 and forwards `/api/*` to `surfalert` through an internal ALB. Locally, `docker compose` runs the same services, with Caddy in place of CloudFront and S3, a `mongo` container in place of Atlas, and `.env` in place of Secrets Manager; MCP is on only there. The infrastructure is in [`infra/`](infra) (Terraform).

| Service | Responsibility |
| --- | --- |
| `web` | The React page (`web/`). On AWS it sits in S3 behind CloudFront; locally Caddy serves it. Either way `/api/*` goes to `surfalert`, so the page and the API share one origin and the sign-in cookie needs no CORS |
| `surfalert` | Public HTTP API, user preferences and report history in MongoDB, the per-user daily schedule, re-checking a spot's users when its data changes, alert decisions, notification delivery |
| `surfservice` | Fetches and merges forecast data, refreshes every spot every 3 hours and announces the spots whose data changed, caches it in Redis per spot, checks the weekend against each user's ranges, writes the report; serves the hourly forecast to `surfalert` over an internal HTTP port that is not published |
| `rabbitmq` | The broker between the two services: requests for reports, finished reports, and spots whose forecast changed. On AWS a small Fargate service at `rabbitmq.swellwatch.local` |

Reports go through RabbitMQ because they are background work that must not be lost. The hourly forecast is a synchronous lookup, so `surfalert` calls `surfservice` over HTTP and proxies the answer; clients only ever talk to `surfalert`.

Data sources (free, no API key):

- [Open-Meteo Marine API](https://open-meteo.com/en/docs/marine-weather-api): `wave_height` (the swell checked against your range, converted to feet), plus `swell_wave_period` and `swell_wave_direction` for display
- [Open-Meteo Forecast API](https://open-meteo.com/en/docs): `wind_speed_10m` in knots, `wind_direction_10m`, and daily `sunrise` and `sunset`
- [NOAA CO-OPS](https://api.tidesandcurrents.noaa.gov/api/prod/): hourly tide heights in feet above mean lower low water (checked against your range), and high and low tides

All three are fetched 8 days ahead, so the weekend is in range from any day of the week. `wave_height` is the modeled open-water size and reads smaller than Surfline's breaking surf height; set your swell range in these numbers (compare them with what you see at the beach a few times) rather than converting.

## Run it

Requires Docker.

```bash
docker compose up -d --build
```

Open the web app at [localhost:8080](http://localhost:8080), sign in with Google (set it up first: see [Sign-in with Google](#sign-in-with-google)), then set up your spot in Settings.

If ports 8080 or 8081 are taken on your machine:

```bash
WEB_PORT=18080 API_PORT=18081 docker compose up -d --build
```

To work on the page with live reload, run the backend with Docker and Vite on your machine (Node 20 or later); Vite forwards `/api` to `localhost:8081`:

```bash
cd web && npm install && npm run dev   # http://localhost:5173
```

List the spots:

```bash
curl localhost:8081/spots
```

Saving your settings (on the website, or through Claude) sends a first report right away.

Run the scheduled jobs on demand instead of waiting for cron (enabled by `ENABLE_JOB_API`, on by default in `docker-compose.yml`):

```bash
curl -X POST localhost:8081/jobs/daily
curl -X POST localhost:8081/jobs/check
```

Without a notification channel configured, messages are printed to the `surfalert` log:

```bash
docker compose logs -f surfalert
```

Example output:

```
SwellWatch | Doheny State Beach, CA | Weekend Dec 12-13
Consider moving your weekend plans to Sunday.

Sat, Dec 12 — not good
Closest at 9 AM: swell 1.6 ft (under 2), wind 11 kt (over 8), tide 2.3 ft

Sun, Dec 13 — good
• 7–9 AM: swell 2.4–2.9 ft, wind 3–6 kt, tide 1.8–3.2 ft
• 1–4 PM: swell 3.4–3.5 ft, wind 2–4 kt, tide 1.3–3.6 ft

Your ranges: swell 2–4 ft, wind up to 8 kt, tide 1–4.5 ft
```

A day whose daylight has already passed shows `already over` and counts as not good. A check alert starts with `Weekend update: the forecast changed.`

### Notifications

Messages go out on every channel the user lists in `contacts` and the server has enabled (`GET /channels`). With no enabled channel, they are printed to the `surfalert` log.

Each channel implements `notify.Sender` in [`surfalert/notify`](surfalert/notify). Telegram and SMS (through Twilio) are implemented; email addresses are already validated, so adding email is one new `Sender` plus its configuration. Every delivery is recorded per report and channel, so when one channel fails and the message is retried, channels that already got it are skipped. Errors that a retry cannot fix (a blocked bot, a bad chat id, an invalid or unsubscribed phone number) are logged and not retried.

#### SMS (Twilio)

1. Create a [Twilio](https://www.twilio.com/try-twilio) account. From the Console home page, copy the **Account SID** (`AC...`) and **Auth Token**.
2. Buy a phone number that can send SMS (Phone Numbers > Buy a number), or create a Messaging Service and add the number to it.
3. To text US numbers, register the number: A2P 10DLC for a local number, or toll-free verification for a toll-free one (Messaging > Regulatory Compliance). Until that is approved, messages may be blocked. A trial account can only text numbers you have verified in the Console.
4. Add to `.env` and restart with `docker compose up -d surfalert`:

```bash
TWILIO_ACCOUNT_SID=AC...
TWILIO_AUTH_TOKEN=...
TWILIO_FROM=+15551234567   # or the Messaging Service SID, MG...
```

5. Enter your phone number in Settings, or send `"contacts":{"sms":"+15557654321"}` in your preferences.

Typographic characters in the report (dashes, bullets) are sent as plain ASCII, so each text stays in the GSM-7 encoding of 160 characters per segment. A full report is still several segments, and Twilio bills each one. A user who replies STOP is unsubscribed by Twilio, and later sends to that number fail permanently.

#### Telegram

1. Create a bot with [@BotFather](https://t.me/BotFather) and copy its token.
2. Send your bot any message, then open `https://api.telegram.org/bot<TOKEN>/getUpdates` and copy `result[0].message.chat.id`.
3. Put `TELEGRAM_BOT_TOKEN=<TOKEN>` in a `.env` file next to `docker-compose.yml` and restart: `docker compose up -d surfalert`.
4. Enter the chat id under Telegram in Settings and save. The first report arrives within a few seconds.

## API

| Method and path | Description |
| --- | --- |
| `GET /spots` | List the spots |
| `GET /channels` | Notification channels enabled on this server |
| `GET /spots/{spot_id}/forecast?swell_min_ft=&swell_max_ft=&wind_min_kt=&wind_max_kt=&tide_min_ft=&tide_max_ft=` | Hour-by-hour forecast from the current hour on, each hour checked against the ranges (`good`, `daylight`, and `misses` such as `wind 11 kt (over 8)`), plus the next 8 tides and the weekend plan. A metric with neither bound given uses its default range. Use it to preview settings before saving them |
| `GET /auth/google/login` | Start signing in: redirects to Google |
| `GET /auth/google/callback` | Where Google sends the browser back; starts a session and redirects to the page |
| `POST /auth/logout` | End the session (204) |
| `GET /me` | The signed-in account: `user_id`, `email`, `name`, `picture`. 401 when signed out |
| `POST /me/preferences` | Create or update your preferences; queues a first report and returns `next_daily_at` |
| `GET /me/preferences` | Your preferences, plus `last_weekend` and `last_verdict` (what you were last told) and `next_daily_at` (when the next daily report is due). 404 before you first save |
| `DELETE /me/preferences` | Unsubscribe and delete your reports (204). The account stays |
| `GET /me/reports?limit=10` | Your reports, newest first (`limit` 1–50) |
| `POST /jobs/{daily\|check}` | Run a job for every user now (`daily` sends to everyone regardless of their time); only when `ENABLE_JOB_API=true` |
| `GET /healthz` | Liveness |
| `/mcp` | MCP server for Claude (see below); only when `MCP_USER` is set |

```bash
curl 'localhost:8081/spots/manasquan/forecast?swell_min_ft=2&swell_max_ft=4&wind_max_kt=8&tide_min_ft=1&tide_max_ft=4.5'
```

The `/me` routes need the session cookie, so they are called from the signed-in page. There is no route that takes a user id: nobody can read or change another user. The spot list and forecasts are public. `/jobs` and `/mcp` have no sign-in of their own, so keep them off anywhere public.

## Sign-in with Google

surfalert signs people in with Google using OpenID Connect's authorization code flow with PKCE:

1. **Sign in with Google** opens `/api/auth/google/login`. surfalert makes a random `state`, `nonce` and PKCE verifier, keeps them in a 10-minute HttpOnly cookie, and redirects to Google.
2. Google sends the browser back to `/api/auth/google/callback?code=...&state=...`. The `state` must match the cookie, so nobody can finish a sign-in they did not start. surfalert trades the code and the PKCE verifier for tokens, and verifies the ID token: Google's signature, the client id, the issuer, the expiry, and the `nonce`. The email must be verified, and on the `ALLOWED_EMAILS` list if one is set.
3. The account is found or created by Google's stable subject id (not the email, which can change). A new account gets a random `user_id`, which preferences and reports use.
4. A session starts: the browser gets a random token in an HttpOnly, `SameSite=Lax` cookie (also `Secure` when `PUBLIC_URL` is https), valid for 30 days. MongoDB stores only its SHA-256 hash, so a copy of the database does not hand out live sessions, and a TTL index deletes expired ones. Signing out deletes the session on the server too.

Every `/me` route looks up the session and acts on that account only. The page cannot read the cookie; it asks `GET /me` who is signed in, and shows the sign-in page on any 401.

To set it up:

1. In the [Google Cloud console](https://console.cloud.google.com/), create a project.
2. Open **Google Auth Platform** and fill in **Branding** (app name and support email). Under **Audience**, choose **External** and leave it in **Testing**, then add your Google account under **Test users**: in Testing only test users can sign in. The app asks only for `openid`, `email` and `profile`, which need no Google review.
3. Under **Clients**, create a client of type **Web application**. Add the authorized redirect URI `http://localhost:8080/api/auth/google/callback` (for another address, `PUBLIC_URL` + `/api/auth/google/callback`).
4. Put the client id and secret in `.env`, then restart with `docker compose up -d surfalert`:

```bash
GOOGLE_CLIENT_ID=....apps.googleusercontent.com
GOOGLE_CLIENT_SECRET=...
```

The log says `Google sign-in is on` with the redirect URI it uses, which must match the one registered with Google exactly.

To keep data saved before sign-in existed (preferences and reports under a user id such as `jc`), sign in once, then point the new account at the old id:

```bash
docker compose exec mongo mongosh swellwatch --eval \
  'db.accounts.updateOne({email: "you@gmail.com"}, {$set: {user_id: "jc"}})'
```

## Claude (MCP)

surfalert serves an MCP server over Streamable HTTP at `http://localhost:8081/mcp`, so Claude can check the forecast and change your settings in conversation. MCP has no sign-in of its own yet: every tool acts as the user id in `MCP_USER` (`jc` in `docker-compose.yml`; `GET /me` shows yours), so keep it on your own machine.

| Tool | What it does |
| --- | --- |
| `list_spots` | The spots and their ids |
| `get_my_settings` | Your spot, ranges, daily report time and next report |
| `get_weekend_forecast` | The weekend verdict, the same report text Telegram shows, daylight hours and tides. Uses your ranges; takes an optional `spot_id` to check another spot. Fetches the newest data first (see below); `refresh: false` uses the cached copy instead, which is faster. If the sources do not respond, it fails with a timeout rather than answering with older data |
| `update_my_settings` | Change only the fields given; then a confirmation and the latest report go to your Telegram, as when saving on the website |
| `get_recent_reports` | The reports you were sent, newest first |

Connect it from Claude Code:

```bash
claude mcp add --transport http swellwatch http://localhost:8081/mcp
```

Or from Claude Desktop, through the `mcp-remote` bridge (needs Node.js), in `~/Library/Application Support/Claude/claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "swellwatch": { "command": "npx", "args": ["-y", "mcp-remote", "http://localhost:8081/mcp"] }
  }
}
```

## Preferences

| Field | Default | Meaning |
| --- | --- | --- |
| `user_id` | set by the server | Your account's id; any value sent is replaced with it |
| `spot_id` | required | One of `GET /spots` |
| `swell_ft` | `{"min": 2, "max": 4}` | Swell (Open-Meteo `wave_height`) in feet |
| `wind_kt` | `{"max": 8}` | Wind speed in knots |
| `tide_ft` | `{"min": 1, "max": 4.5}` | Tide height in feet above mean lower low water; may be negative |
| `notify_at` | `"06:00"` | When the daily report goes out, as 24-hour `HH:MM` |
| `timezone` | the spot's time zone | IANA time zone for `notify_at`, like `America/Los_Angeles` or `America/New_York` (abbreviations such as `PST` are not accepted) |
| `contacts` | none | Map of channel to address: `telegram` (chat id), `email`, `sms` (E.164, like `+15551234567`). Each channel must be enabled on the server |

Each range takes an optional `min` and `max`, both inclusive; a missing bound means no limit on that side, and a range left out entirely (or sent as `{}`) gets the default. `min` must not exceed `max`, and swell and wind bounds must not be negative.

`POST /me/preferences` replaces everything for the user, so send the whole object, ranges and contacts included, each time. A frontend can load the current values with `GET /me/preferences`, preview new ones with `GET /spots/{spot_id}/forecast`, and save with `POST /me/preferences`.

## Configuration

| Variable | Default | Service |
| --- | --- | --- |
| `TELEGRAM_BOT_TOKEN` | empty (Telegram disabled) | surfalert |
| `TWILIO_ACCOUNT_SID`, `TWILIO_AUTH_TOKEN`, `TWILIO_FROM` | empty (SMS disabled) | surfalert; all three are needed. `TWILIO_FROM` is the sending number in E.164 or a Messaging Service SID (`MG...`) |
| `REPORT_RETENTION` | `720h` | surfalert; stored reports and delivery records older than this are deleted by MongoDB TTL indexes. To change it later, drop the `generated_at_ttl` and `sent_at_ttl` indexes first |
| `ENABLE_JOB_API` | `false` in the binary, `true` in `docker-compose.yml` | surfalert |
| `SURFSERVICE_URL` | `http://surfservice:8082` | surfalert |
| `GOOGLE_CLIENT_ID`, `GOOGLE_CLIENT_SECRET` | empty (sign-in off) | surfalert; the Google OAuth client (see [Sign-in with Google](#sign-in-with-google)). Keep them in `.env` |
| `PUBLIC_URL` | `http://localhost:8080` | surfalert; where people open the page. Google redirects to `PUBLIC_URL/api/auth/google/callback`, and an `https` address makes cookies `Secure` |
| `ALLOWED_EMAILS` | empty (any Google account) | surfalert; comma-separated emails allowed to sign in |
| `MCP_USER` | empty (MCP off) in the binary, `jc` in `docker-compose.yml` | surfalert; the user id every MCP tool acts as. MCP has no sign-in of its own, so local use only |
| `REFRESH_INTERVAL` | `3h` | surfservice; how often each spot is re-fetched and compared with the cache. Runs at multiples of the interval in UTC (00:00, 03:00, ...) and once at startup |
| `CACHE_TTL` | `6h` | surfservice; must be longer than `REFRESH_INTERVAL`. The refresher keeps the cache warm, so this only matters if it stops (keys `surf:conditions:v2:<spot_id>` and `surf:hash:v2:<spot_id>`) |
| `PORT` | `8081` / `8082` | surfalert / surfservice |
| `WEB_PORT`, `API_PORT`, `MONGO_PORT` | `8080`, `8081`, `27019` | docker-compose; host ports for the web app, the API and MongoDB |

## Forecast refresh and change alerts

Every `REFRESH_INTERVAL` (3 hours), `surfservice` fetches every spot from the APIs and fingerprints the result (a SHA-256 of the data, ignoring the fetch time):

| Data compared with the cache | Cache | Users |
| --- | --- | --- |
| Changed (or nothing cached yet) | Replaced with the new data | A `SpotUpdate` goes on `surf_spot_update_queue`; `surfalert` queues a check for every user of the spot, and each user is notified only if their weekend verdict changed |
| Unchanged | Kept as is; only its expiry is extended | Nobody is re-checked |

Daily reports do not depend on this: each user gets one at their own time, read from the cache. Wind models such as NOAA's HRRR update hourly, so most refreshes count as changed; the verdict check is what keeps users from hearing about small changes. If an update cannot be published, the fingerprint is dropped so the next refresh announces the change again.

Each request to the forecast sources is retried up to 3 times, after 1, 2 and 4 seconds, when the failure is likely to pass: a network error, a timeout (10 seconds per attempt), a 5xx (NOAA sometimes answers 504) or a 429. Other errors, such as a 400, fail at once. A refresh as a whole is limited to 45 seconds. If NOAA still fails, the cached tides are kept: tide predictions are astronomical and do not change between fetches.

A refresh can also be forced for one spot, through `get_weekend_forecast` in Claude (it refreshes unless given `refresh: false`), or surfservice's internal `POST /refresh/{spot_id}`. It fetches right away, however recently the spot was fetched, and then runs the same steps as the scheduled refresh: the cache is replaced only if the data changed, and a change it finds reaches the spot's users the same way. If it fails after the retries, `POST /refresh` answers 504 and the cache is left as it was; Claude is told the request timed out and to try again in a few minutes. surfalert waits up to 50 seconds for it, longer than the 45-second refresh limit, so surfservice always gets to answer.

## Daily schedule

Each user document stores `next_daily_at`, the next moment their report is due, computed from `notify_at` in their `timezone` (daylight saving included). Once a minute `surfalert` finds the users that are due, claims each one by moving `next_daily_at` to the following day only if it still holds the value it read, and queues the report. The claim is a single conditional update, so two `surfalert` instances never send the same report twice. If `surfalert` was down at a user's time, the report goes out once when it comes back.

## Tests

```bash
docker run --rm -v "$PWD":/src -w /src golang:1.26-alpine go test ./...
```

## Adding a spot

Spots live in [`shared/spots.go`](shared/spots.go). Each needs coordinates, the nearest NOAA tide station id, and a time zone. The tide station must be a reference station with hourly predictions: subordinate stations (type `S` in NOAA's station list) only publish highs and lows, so pick the nearest reference station instead; the compass direction the beach faces is kept for reference but no longer used by the weekend rule. Every spot gets its own cache entry, so users of the same spot share one fetch.

## Plan

部署到 AWS：CloudFront + S3 + ECS Fargate，不用买域名，现有代码基本不用改。

```
浏览器 ──HTTPS──▶ CloudFront（https://dxxxx.cloudfront.net，自带证书）
                  │
                  ├─ /api/*  ──▶ 内部 ALB（通过 VPC origin，不暴露公网）──▶ surfalert
                  │                                                         │ Cloud Map 内部 DNS
                  │                                                         ▼
                  │                                                   surfservice + Redis
                  └─ 其他路径 ──▶ S3（私有，构建好的 React 文件）

RabbitMQ 跑在 Fargate 上 · 托管服务：MongoDB Atlas M0 · Secrets Manager · CloudWatch Logs
```

| 组件 | 用什么 | 说明 |
| --- | --- | --- |
| 入口和 HTTPS | CloudFront 默认域名 | 不买域名；页面和 API 在同一个域名下，登录 cookie 和 Google 回调都能用 |
| 前端 | S3 + CloudFront | bucket 私有，只有 CloudFront 能读；一个 CloudFront Function 把 `/settings` 这类页面路径改写成 `index.html`，不影响 `/api` |
| API 入口 | 内部 ALB | 只有 CloudFront 能访问到 |
| 运行服务 | ECS Fargate，ARM（Graviton） | 三个任务：surfalert；surfservice + Redis sidecar（Redis 只是缓存，丢了会重新抓）；RabbitMQ。各 1 个实例 |
| 服务发现 | Cloud Map | `surfservice.swellwatch.local`、`rabbitmq.swellwatch.local` |
| 消息 | RabbitMQ 官方镜像，作为 Fargate 服务（0.25 vCPU / 1 GB） | 代码不改。没用 Amazon MQ：这里最小的 RabbitMQ 规格是 `mq.m7g.medium`，每月约 $85，自己跑约 $12。代价是任务被替换时队列里还没处理的消息会丢，影响很小 |
| 数据库 | MongoDB Atlas M0 | 免费，和 AWS 同区域 |
| 登录 | Google 登录 + `ALLOWED_EMAILS` | 只放行自己的邮箱 |
| 不上云 | MCP、`/jobs` | 没有自己的登录，只在本地开 |
| 密钥 | Secrets Manager | Telegram token、Google client secret、Atlas 连接串、RabbitMQ 密码和连接串 |
| 日志 | CloudWatch Logs | 保留 7 天 |
| 基础设施 | Terraform，state 存在 S3 | 区域 `us-east-2`（新版简化账号被 SCP 限制只能用这个区域） |
| CI/CD | GitHub Actions，用 OIDC 登录 AWS | 测试 → 构建 arm64 镜像推到 ECR → 更新 ECS → 前端 `s3 sync` → 刷新 `index.html` 缓存。GitHub 里不存长期的 AWS 密钥 |

省钱：任务放在公有子网里，不用 NAT Gateway（每月省三十多美元），安全组只放行 ALB。估计每月约 $55（不到 $2/天），录完 demo 就 `terraform destroy`。

本地不变：`docker compose` 里由 Caddy 代替 CloudFront + S3（提供页面、把 `/api` 转给 surfalert）。

- Deployed on **AWS ECS Fargate** (Graviton) behind CloudFront, with the React frontend on S3 and the API on an internal ALB, with RabbitMQ on Fargate and MongoDB Atlas; defined all infrastructure in **Terraform** and shipped through **GitHub Actions with OIDC** (no long-lived AWS keys).
- Added **Google sign-in** (OpenID Connect with PKCE, hashed server-side sessions), and exposed forecasts and settings as an **MCP server**, so Claude can check conditions and update a user's alerts in conversation.
