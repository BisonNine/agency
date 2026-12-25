# Agency alerts

Every alert Agency raises through `github.com/tenebris-tech/alerter`. The
**alert id** is the alerter's `EventID` field: repeats of the same title with
the same id inside the suppression window (ten minutes) are counted, not
re-sent, so the id names the thing that failed. Where alerts go, and the record
format, are described in `manual/admin/alerts.md`.

**Repeats.** A condition that lasts (a model out of credit, a rejected token,
a channel whose sends fail) is met again on every retry, for days, and the
alerter's ten-minute window is shorter than the pause between two retries. An
alert marked **once, then daily** below is therefore raised when the condition
is first met and then at most once every 24 hours (`alerts.RemindEvery`) while
it is still being met; that reminder's description ends with since when and
how many were held back ("; ongoing since Nov 14 09:02, 47 more since the last
alert"). The row says what ends the condition; after that a new occurrence
alerts at once. This is `alerts.Incidents` (`alerts/incidents.go`), kept in
memory, so a restart starts afresh. The alerter's ten-minute window still
applies to every alert, so a condition that ends and returns within ten
minutes of its alert, or a model whose cooldown is cleared that soon, is not
alerted twice. Use it for a new alert of this kind rather than
relying on that window.

**Priority.** The alerter has three levels: Normal, Urgent and Emergency.
Every Agency alert is Normal: written to the log and delivered on the
configured channels at their normal priority. Urgent and Emergency are for
something that must reach a person now, any hour of the day; none of
Agency's alerts qualifies today. The Priority column is blank for Normal,
`*` for Urgent and `**` for Emergency.

| Alert id (`EventID`) | Priority | Alert | Comments |
|---|---|---|---|
| `<provider>/<model>` | | Model authentication or billing failure | Raised on the first `auth` or `billing` failure, before any retry: a CLI logged out, an API key revoked, credit exhausted. The model is parked; no retry fixes it. **Once, then daily** per model: the model is parked again each time its cooldown ends and something tries it, and those re-parks are held. Ended by the model answering (see "Model working again"); clearing its cooldown (`/cooldowns clear`, `/retry`) does not end it but lets its next failure alert without waiting for the day to pass. Description gives the cooldown length, the failure count, the reason and the HTTP status (none for a timeout). Source: `providers/cooldown.go`. |
| `<provider>/<model>` | | Model parked after repeated failures | Raised for any other failure reason (rate limit, timeout, server error) only once the 1/3/5-minute escalation is used up and the model settles into its category cooldown, so one transient error alerts nobody. **Once, then daily** per model, ended and re-armed as above, and separate from the alert above: a model parked for rate limits that then loses its credit alerts for that too. Same description as above. Source: `providers/cooldown.go`. |
| `<provider>/<model>-up` | | Model working again | A model alerted as failing (either alert above) answered a request. Raised once; a failure after it is a new problem and alerts at once. A model nothing uses any more raises nothing, since only a request shows that it works. Description names the model and since when it had been failing. Source: `providers/cooldown.go`. |
| `<MCP server name>` | | MCP `<name>` down | A server has been unreachable (its first connect or a reconnect keeps failing) for five minutes (`downAlertAfter` in `mcp/health.go`); raised on the first failed attempt after that, so a server slow to come up after a reboot, or restarted for an upgrade, alerts nobody. Retries wait 30 s, doubling to at most 10 minutes, so the alert lands about 7.5 minutes into an outage. Raised once ("down since HH:MM"), then at most once every 24 hours ("still down since Nov 14 09:02", `alerts.RemindEvery`) while it stays down; other failed retries do not alert. Its tools are missing until it reconnects, or use Reconnect on the MCP servers page. Description is the reason in one line (the stdio server's last stderr line when it wrote one); details carry the full error and the last stderr lines. Source: `mcp/health.go`, `mcp/manager.go`. |
| `<MCP server name>-up` | | MCP `<name>` up | A server reported down has reconnected. Description gives how long it was down. An outage that ended before its down alert was due raises nothing. Source: `mcp/health.go`. |
| `mcpserver` | | MCP host server stopped | Agency's own MCP server (the one external clients and CLI providers use for host tools) died after startup. Agency shuts down and exits with status 3 so the service manager restarts it. Details carry the error. Source: `internal/gateway/fatal.go`. |
| `http` | | HTTP listener stopped | The loopback HTTP listener (IPv4 or IPv6) or the HTTPS listener died after start (a bind failure at start stops Agency with an error instead). Agency shuts down and exits with status 3 so the service manager restarts it. Details carry the address and error. Source: `internal/gateway/fatal.go`. |
| `agent-loop` | | Agent loop stopped | The agent loop returned an error; no inbound message can be processed, so Agency shuts down and exits with status 3 for the service manager to restart it. Details carry the error. Source: `internal/gateway/fatal.go`. |
| `<channel name>` | | Channel failed to start | The channel's Start has failed `StartRetryAlertAfter` (ten, in `channels/tuning.go`) times in a row since Agency started or reloaded. Retrying continues indefinitely at the backoff ceiling (`StartRetryMax`, five minutes) until it starts or Agency stops; raised once per start. Details carry the latest start error; success is logged as "Channel started after retries". Source: `channels/manager.go`. |
| `<channel name>` | | Channel send failed | An outbound message or file was dropped by a channel that reports itself not running, or after its send retries (or at once for a permanent error such as a rejected request). Never raised for a recipient that is offline or can't be reached (`ErrRecipientOffline`, `ErrRecipientNotFound`, reported by the device, Telegram, Slack, Discord and WebUI channels; logged as a warning), an unknown channel (`ErrUnknownChannel`) or a receive-only account. **Once, then daily** per channel, ended by a message or file the channel delivers; every dropped send is logged ("Send failed"). The description says "a message" or "a file" and, when the send was retried, how many times. Details carry the last send error, including the platform's reason. Source: `channels/manager.go`. |
| `<channel name>` | | Channel receive loop stopped | The device listener failed. The channel still reports running and re-listens with backoff (`ConnRetryMin` to `ConnRetryMax`, two seconds to one minute), retrying a refused bind the same way; raised once per outage, and recovery is logged as "Device listener restored". Details carry the error. Source: `channels/device`. |
| `<platform>` | | `<Platform>` down: `<channels>` | Channels of one platform (`telegram`, `slack`, `discord`, `matrix`, `secmsg`) have had no working connection to their service for `ConnDownAlertAfter` (ten minutes, in `channels/tuning.go`) although they kept retrying: Telegram polls failing (5xx, 429, network, 409 from another poller), Slack Socket Mode or Matrix sync not reconnecting, Discord gateway disconnected, SecMsg daemon unreachable. Raised by the first channel of the platform to pass the threshold, counting every channel of the platform then down ("7 bots, no working connection for 10m"; "connection" for Matrix and SecMsg); the title names the channels, up to three and then "+N more" ("Telegram down: telegram-alice"); channels that pass it later join silently, and a channel that stops leaves. Retries continue; each channel's recovery is logged as "Channel connection restored". Details list the affected channels and the latest error, with Telegram bot tokens redacted. For Telegram, each bot named in the alert is checked once before it is sent (getMe and getWebhookInfo with the bot's own token, at most 15 s in all), and details add "Bot check: working" or "Bot check: failing (502)" (the HTTP status, or "no response") and "Waiting messages: N"; with several bots, one line each ("Bot check telegram-alice: failing (502), 3 waiting"). Each check is also logged as "Connection check". Bots that join the outage later are not checked. Source: `channels/connwatch.go`, `channels/telegram`. |
| `<platform>-up` | | `<Platform>` up: `<channels>` | Every channel counted in a "`<Platform>` down" alert has reconnected or stopped, and at least one reconnected; the title names the channels that reconnected (a channel that stopped is not named). Description gives how long the outage lasted ("back after 18m"). An outage whose channels all stopped instead ends without it. Source: `channels/connwatch.go`. |
| `<channel name>` | | Channel credentials rejected | Slack rejected the app token (`invalid_auth`, `token_revoked`, `account_inactive`, `not_authed`) or the Matrix homeserver answered `M_UNKNOWN_TOKEN`. No retry fixes it; the channel keeps retrying every minute in case the token is restored. **Once, then daily** per channel (`BaseChannel.AlertLasting`), ended by a connection that works; a channel rebuilt because its settings changed starts afresh, so a token replaced with another bad one alerts at once. Details carry the error. Source: `channels/slack`, `channels/matrix`. |
| `<channel name>` | | Telegram polling failed | Telegram answered the long poll with 401 Unauthorized: the bot token was revoked or is wrong. No retry fixes it; the poll keeps retrying every minute. **Once, then daily** per bot, ended by a poll that works, like "Channel credentials rejected". Every other poll failure is retried and counts toward "Telegram down" instead. Source: `channels/telegram`. |
| `<channel name>-refused` | | Sender not allowed | Someone who is not in the channel's `allow_from` wrote to an agent (a direct message, a mention of the agent, a command) and was refused by the inbound gate; nothing they sent reached an agent. Also raised for a bot or webhook writing on a channel that allows `*`, since those are admitted only by id. Messages overheard in a shared room from people who are not allowed are ordinary traffic and raise nothing. **Once, then daily** per channel; nothing ends it (no later event shows the sender has stopped), so a restart is what re-arms it. Description names the sender's id and display name; details carry the channel, the canonical id (the value to put in `allow_from` to admit them) and the chat. Each refusal is also logged ("Inbound message refused: sender not in allow_from"). Source: `channels/base.go` (`Admit`). |
| `SecMsg (<name>)` | | SecMsg account discovery failed | The SecMsg daemon could not be asked for its accounts: accounts already running keep running, none is added before the next config reload. Raised once per streak of failures. Description gives the daemon address. Source: `channels/manager.go`. |
| `SecMsg (<name>)` | | SecMsg has no linked accounts | The daemon answered but has no linked account; link one in the WebUI. Source: `channels/manager.go`. |
| `<cron job id>` | | Scheduled job failed | A cron job did not run: the handler returned an error, the agent has no default channel, an operator job lacks channel/to, the configuration is not loaded, or the message could not be queued. The job's state records the error and the next run is still scheduled. **Once, then daily** per job: a job whose every run fails alerts on the first, ended by a run that succeeds or by removing the job; every failed run is logged ("job failed"). Source: `cron/service.go`, `tools/schedule/cron.go`. |
| `cron-store` | | Cron store unreadable | `jobs.json` could not be read or parsed when the cron service started (at startup or on a config reload). It was renamed to `jobs.json.unreadable-<yyyymmdd-hhmmss>` (with `-<n>` added if that name is taken) and an empty store took its place, so no scheduled jobs are running. If it could not be renamed, it is left untouched, no jobs run and nothing saves over it until it is repaired. Source: `cron/service.go`. |
| `cron-store` | | Cron store not saved | A job-state write failed (disk full, permissions). Jobs keep running from memory and drift from disk; changes are lost on restart. Source: `cron/service.go`. |
| `session-store` | | Session not saved | A conversation could not be written to its session store, so history is being lost. One id for every session, so a full disk produces one alert. **Once, then daily** per agent (a clone counts as its source, all other temporary agents as one), ended by a turn of that agent that is recorded and saved. Source: `agent/loop_turn.go`. |
| `service-tokens` | | Service tokens not loaded | The service-token file could not be read: external MCP clients using `agency token` credentials are rejected (at boot) or keep the previously loaded set (on a later change). Source: `internal/gateway/mcp_host.go`. |
| `config` | | Config file invalid | The config file on disk changed but could not be loaded or validated, so the edit was not applied. The running configuration is unchanged, but the next restart fails on this file. Source: `internal/gateway/config_watcher.go`. |
| `model-ref:<site>` | | Agent references a missing model | A model list or model setting (the site, e.g. `agents.list[Alice].models`) names a model that no longer exists, typically one deleted before the delete guard existed. At startup or on a config reload it is removed from `config.json` (and the running copy) and the agent uses the next model in its list; the rest of the config applies. Raised once per removal, so again only if the reference is put back. If `config.json` cannot be written it is skipped in the running copy only, raised once per site and model per process, and cleared by picking an existing model on the Agents page. A model that is defined but unusable (bad provider) stays in the file and its references are only skipped. Details give the site and model. Source: `internal/gateway/model_refs.go`. |
| `config` | | Config reload failed | A valid config was accepted but applying it failed part way. Services are stopped before a reload, so some may not be running; check the Agency log. Details carry the reload error. Source: `internal/gateway/run.go`. |
| `backup` | | Nightly backup failed | The configuration backup did not run and nothing retries before the next night; usually disk or permissions. Source: `internal/gateway/backup.go`. |
| `<client IP>` | | Device authentication locked out | A client address failed device listener authentication `DeviceAuthFailThreshold` (5) times inside `DeviceAuthFailWindow` (ten minutes, `channels/tuning.go`) and is locked out; connects from it are answered `AUTH_RATE_LIMITED` for one minute, doubling on each further lockout up to an hour. Raised on the first lockout for an address only; later lockouts for the same address are logged at warn. Description gives the address, the count and the lockout length. Source: `channels/device/server.go`. |
| `auth-lockout-ip` | | WebUI login address locked out | A client address reached `LoginIPFailures` (10) failed logins in ten minutes and is locked for `LoginIPLockout` (5 minutes); every further attempt from it restarts the lock. Raised each time a lock starts, not when an attempt extends one. Description names the address, Details the last username tried. Cleared by `agency admin` or a restart. Source: `web/backend/api/auth.go`. |
| `auth-lockout-account` | | WebUI login account locked out | A username (as typed, whether or not it exists) reached `LoginUserFailures` (10) failed logins in ten minutes and is locked for `LoginUserLockout` (10 minutes), from every address; every further attempt for it restarts the lock. Raised each time a lock starts, not when an attempt extends one. Description names the username, Details the last client address. Cleared by `agency admin` or a restart. Source: `web/backend/api/auth.go`. |
| `spend:<yyyy-mm-dd>` | | Daily model spend over threshold | Raised once per UTC day, the first time the day's summed model cost (from the providers' dispatch status) reaches `agents.defaults.daily_spend_alert_usd`; off when that key is 0. Description gives the day, the running total and the threshold. Counts inbound, cron and system-message turns, not sub-agent workers or compaction calls. Source: `agent/dispatch_event.go`. |
| `backup:<archive path>` | | Database failed integrity check | A SQLite database (session archive, cognitive memory, device or fusion token store) failed `PRAGMA quick_check` during a backup and was left out of the archive; the rest of the backup was written. The store is probably corrupt: stop Agency and inspect it, or restore it from an earlier archive. Details carry SQLite's report. Source: `internal/backup/backup.go`. |
| `session-retention` | | Session retention failed | The nightly pass could not delete one or more idle session archives or cogmem pre-migration snapshots (permissions, disk); whatever succeeded stays deleted and nothing retries before tomorrow night. Details carry the errors. Source: `agent/retention.go`. |
| `session-store` | | Session store write failed | A user message, assistant reply, tool call, tool result, or vision message could not be written to the session store, so the turn was abandoned with an error to the user instead of continuing on a history the store did not accept (disk full or unwritable?). **Once, then daily** per agent, counted and ended like "Session not saved". Details carry the store error. Source: `agent/loop_turn.go`. |
| `<session key>` | | Context compaction breaker tripped | Three consecutive automatic compactions failed for the session, so the engine has suspended normal compaction; only the safety-net pass still runs and the context grows until then. Check the summarization model chain (cooldowns, credentials, refusals). Description gives the failure count and agent. Source: `agent/context_manager.go`. |
| `tls-reload` | | TLS certificate reload failed | The certificate or key file changed on disk (mtime, size or symlink target) but the new pair did not load: it does not parse, the key does not match, or the certificate has expired. The previous certificate keeps serving; raised once per broken file state and cleared by the next good pair. Description gives the certificate path. Source: `internal/tlscert/tlscert.go`. |
| `tls-expiry` | | TLS certificate expires soon | An operator-supplied certificate (`gateway.tls.cert_file`) is within 14 days, within 3 days, or past its expiry — one alert per mark per loaded pair; when a check finds several marks passed, only the most urgent is sent and the earlier ones are skipped; a renewed pair resets them. Self-signed certificates renew themselves and never raise this. Source: `internal/tlscert/tlscert.go`. |
| `tls-selfsigned` | | Self-signed TLS certificate renewal failed | The daily check found the self-signed certificate within 30 days of expiry and could not regenerate it (typically `<AGENCY_HOME>/tls` not writable). The old certificate keeps serving until it expires. Source: `internal/tlscert/tlscert.go`. |
| `fusion` | | Fusion token store unavailable | The Fusion (Google, Microsoft) token database could not be opened when the first agent registered its tools, so every Fusion tool is disabled for the life of the process. Source: `tools/fusion/engine.go`. |
| `forum:<forum id>:<run>` | | Forum `<id>` run `<n>` of `<agent>` stopped | A forum's run stopped on an error it does not recover from by itself (a store write that failed during a run, or a forum the startup recovery could not reopen, reported with its latest run, or run 0 when none could be read). It keeps its status on disk and continues with `forum_resume` or at the next start. Raised once per run and process. Details carry the error. A run that is damaged is not this alert: it ends failed and its agent is told. Source: `agent/forum_host.go`. |
| `classifier-state:<agent>` | | Classifier state unavailable | The agent's `classifiers/state.db` could not be opened (permissions, disk, a folder where the file belongs), so none of its classifiers runs. Once per agent (its classifiers folder): raised, logged at error and told to the agent and its chat (the notice tells the agent only the operator can fix it) by the first run of a classifier with `report.errors` on that fails to open it (one with it off only logs at debug and starts no mute), then again once 24 hours (`classifier.ErrorMute`) have passed while it still fails; the failures between are logged at debug. The 24 hours are kept in memory (the count of error notices lives in that very file), so a restart can raise it once more. Check Up marks it, also with the error the service last met when the file looks fine on disk. Description names the agent and the path; details carry the error. Source: `classifier/run.go` (`stateFailed`), `agent/classifier_host.go` (`StateFailed`). |
| `maestro:<agent>` | | Maestro tools disabled | The agent has Maestro enabled but its `maestro/` directory could not be created or prepared, so it has no Maestro tools. Raised on every registry build; repeats per agent collapse. Source: `tools/maestro/global_provider.go`. |
| `cogmem:<agent>` | | Cognitive memory migration failed | The agent's memory database could not be opened or migrated at load, so its memory is unavailable or stale. Source: `cogmemhost/paths.go`. |
| `msgtoken:<agent>` | | Message-token store unreadable | The agent's message-token file is corrupt: existing tokens are ignored and the next save overwrites it. Source: `msgtoken/manager.go`. |
| `msgtoken:<agent>` | | Message-token store not written | A token change could not be saved. A revocation that does not reach disk means the token comes back after a restart. Source: `msgtoken/named.go`, `msgtoken/manager.go`. |
| `msgtoken:named` | | Named message-token store unreadable | The named-token file could not be loaded at startup; named tokens do not work and the next change overwrites the file. Source: `agent/loop.go`. |
| `session-store` | | Session state not persisted | A per-session setting (active model, expose reasoning, show tool activity) could not be written and reverts on restart. Same id as "Session not saved" so a full disk stays one alert. **Once, then daily** per agent, counted like "Session not saved" and ended by a setting that is stored; the description names the first setting refused. Source: `agent/loop_session_state.go`. |
| `subagent-store` | | Sub-agent record not written | A sub-agent task's status or results file could not be written, so it cannot be resumed or reported. Source: `tools/agents/subagent.go`. |
| `allowed-folder:<agent id>:<path>` | | Allowed folder file list not saved | The agent's list of files already seen in a watched allowed folder (kept in its workspace, `state/folderwatch/`) could not be saved; names the agent and the folder. When no list was saved yet, notices for the folder are not sent at all ("New-file notices for <folder> (<agent>) are not sent: …"); when a later save failed, the same files may be reported again. Source: `folderwatch/watch.go`. |
| `voice:<model>` | | Voice transcription rejected | The transcription API of a model in the Transcription task model list answered 401, 402 or 403 (key or credit), or Gemini's 400 with `API_KEY_INVALID`, which persists across requests; voice messages are not transcribed by that model until it is fixed. **Once, then daily** per model, across config reloads, ended by a transcription by that model that works. Other statuses and I/O errors never alert. Source: `voice/transcriber.go`. |
| `voice:config:<model>` | | Speech backend not usable | A model in the Transcription list on the Task models page cannot be used: it is missing from the Models page, or its provider does not serve speech (an OpenAI-style, `gemini` or `elevenlabs` provider does) or lacks its base URL or API key. A model disabled on the Models page raises nothing (it is logged and shown on Check Up). Raised when the transcriber is built (start and every reload). Source: `voice/transcriber.go`. |
| `voice:failed:<channel>` | | Voice message not transcribed | Every model in the Transcription task model list failed on an incoming voice message, so the agent received the audio untranscribed. Details carry the last error (up to 200 characters). Source: `agent/loop_transcribe.go`. |
| `devices:<kind>` | | Device source not started | A device event source failed to start (for example `udevadm` missing); events from it are unavailable. Source: `devices/service.go`. |
| `devices:usb` | | USB device monitor stopped | The `udevadm monitor` stream ended with an error and is not restarted. Source: `devices/sources/usb_linux.go`. |
| `device-store` | | Device store unavailable | The paired-device database could not be opened for a WebUI request; device pages and pairing fail until it can be. Source: `web/backend/api/devices.go`. |
| `logging` | | Log rotation failed | The midnight log roll failed after closing the current files, so file logging may be stopped until a restart. Repeats daily. Source: `internal/gateway/logrotate.go`. |

If the alerts log itself cannot be opened, Agency logs an error in its own
log and runs without alerting; it cannot alert about that.

Known conditions that are **not** alerted yet, because they surface only
inside shared modules that have no alert hook: session archive open/append
failures in ctxengine, cognitive-memory consolidation failures in cogmem, and
Google/Microsoft OAuth refresh failures in MCPFusion. The agreed design is a
typed error-event hook per module (`WithArchiveErrorHook`, `WithRunErrorHook`,
`WithAuthEventHook`), with Agency writing the alert in the hook body; see
"Shared modules" below. That is a separate project.

## Where the alerter comes from

Agency builds one alerter and hands it explicitly to what it constructs
(agent loop, channels, cron, MCP manager and host server, listeners, backup,
log rotation, allowed folder watcher, devices, voice, the API handler). Code with no
owner, such as package singletons, free functions and providers rebuilt per
tool registry, raises through the process default in the `alerts` package,
which Agency sets once at startup. Tests capture the default with
`internal/testalerts.Install`. Scripts that start a test gateway source
`tests/lib/gateway_env.sh`, which exports every `ALERTER_*` channel variable
empty so the gateway does not take the operator's `~/.alerter` channels.

Titles are fixed strings, so the alert log can be searched by them.

## Shared modules

Three failure classes live inside shared modules and are not alerted yet:
session archive open/append failures (ctxengine), consolidation failures
(cogmem) and OAuth token refresh failures (MCPFusion). Matching their log
lines through the logger bridges was rejected as fragile: the messages are
free text with no stable code or agent identity, and a level change upstream
would silently stop an alert.

The agreed design, to be done as its own project, is one typed error-event
hook per module, on the option type each already has, with Agency writing the
alert (title, priority, event id) in the hook body so no module depends on
the alerter or decides operator policy:

- ctxengine: `WithArchiveErrorHook(func(ArchiveError))` with `Op`, `SessionKey`,
  `Path`, `Seq`, `Err`; called from the archive open and append paths. Agency
  raises "Session archive not written" (id `<agent>`).
- cogmem: `WithRunErrorHook(func(RunError))` on the consolidation manager with
  `Job`, `Trigger`, `Stage` (factory or run), `Status`, `Err`. Agency raises
  "Memory consolidation failed" (id `<agent>`; retried on the next trigger,
  repeats collapse).
- MCPFusion: a typed `RefreshError{StatusCode, Body}` from the strategies so
  a revoked token (400/401) can be told from a transient failure, and
  `WithAuthEventHook(func(AuthEvent))` on the Fusion engine with `Kind`
  (refresh failed, client reported error), `Tenant`, `Service`, `AuthType`,
  `StatusCode`, `Message`, `Err`. Agency raises "OAuth token refresh rejected"
  (id `<agent>/<service>`) and "OAuth client reported error".

Each is a minor version bump of its module, then a `go get` in Agency and four
rows in this file.
