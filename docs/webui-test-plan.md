# WebUI test plan

Regression coverage for the Agency web interface. Every step below has an ID, a
process, and an expected result, so it can be followed by hand — and every one is
also automated in `tests/frontend-e2e.mjs`, which prints the same IDs. There are
187 checks in all; the runner prints the same tally at the end.

The WebUI holds no product name of its own: it shows the names the server
fills into the page it serves (title and `product-*` meta tags) and returns
(`name`, `short_name`, `binary_name` on `GET /api/auth/status` and
`GET /api/system/version`). Below, *the product name* means `name` from either
response; the runner reads it once at start and compares against it.

```
export AGENCY_E2E_USER=<admin>  AGENCY_E2E_PASSWORD=<password>
node tests/frontend-e2e.mjs                      # whole plan
node tests/frontend-e2e.mjs --only F,J           # selected groups
node tests/frontend-e2e.mjs --base http://host:port
```

## Before you start

**Run it against a dev instance, never production.** Groups F, G, N, R, T and U
write, and K12 turns the first module off and on again (it puts every module switch back as it was read). All six revert what they change — the agent created in F is deleted, the
fields edited in G (including a task model's Images settings) and the HTTPS port edited in R are restored to the values read
beforehand, the memory domain N creates is deleted at the end, the card and
agent T creates are removed, and the task models block U edits is put back as it was read — but a crash
mid-run would leave the change behind. I12 adds and removes a disabled temporary model only when no model's request timeout exceeds the turn timeout. N only ever touches the `e2e-probe`
domain it created, so an agent's real memory is not at risk, but it is still a
write. R8 regenerates the self-signed certificate (a new self-signed one takes
its place; browsers that accepted the old one warn again) and is skipped with a
note when the instance uses its own certificate or has HTTPS off. The runner
refuses port 18790 unless `--allow-prod` is passed.

**HTTPS on the dev instance.** Group R reads the certificate through
`GET /api/tls` whatever the listener state, but R8 (regenerate) only runs with
HTTPS on (`gateway.tls.mode` not `off`, a self-signed certificate, and the
listener started at least once so a certificate exists). R5 and R9 report what
is there either way. R10 expects no restart to be pending when it starts, so
restart the dev instance after changing listener settings by hand.

| Requirement | Notes |
|---|---|
| A running Agency | `make build && cp build/agency ~/bin/agency && sudo systemctl restart agency-dev` |
| An admin account | The WebUI and `/api/*` are behind a login. Create the account on the dev instance with `agency admin`, then `export AGENCY_E2E_USER=… AGENCY_E2E_PASSWORD=…`. The runner signs in first and stops with that instruction if it cannot |
| At least one agent, model and provider | The plan asserts against live data; an empty install fails A3 |
| Playwright + Chromium | Found in the npx cache under the home directory; override with `PLAYWRIGHT_MODULE` / `CHROME_PATH` |

**Every request below carries the session.** The runner keeps one browser
context, so the cookie from `POST /api/auth/login` goes with every page it opens
and every API probe it makes. Following the plan by hand, sign in once with a
cookie jar and pass it to each `curl`:

```
curl -c jar -H 'Content-Type: application/json' \
     -d '{"username":"<admin>","password":"<password>"}' $BASE/api/auth/login   # 204
curl -b jar $BASE/api/config
```

Only `/health`, `/ready` and the three `/api/auth/*` endpoints answer without
it; anything else under `/api/*` is `401`. Where a step says **anonymous**, run
it without the jar.

**Wait for startup before testing.** `/health` answers as soon as the listener
binds; `/ready` only answers 200 once the channels and the MCP host are up. Poll `/ready`, not
`/health`, or early steps race the boot:

```
until curl -sf http://127.0.0.1:8077/ready >/dev/null; do sleep 1; done
```

---

## A. Preconditions

| ID | Process | Expected |
|---|---|---|
| A1 | `curl -i $BASE/health` | `200`, `{"status":"ok"}` |
| A2 | `curl $BASE/api/system/version` | Matches `<semver>+<8 hex> [<14 digits>]`, e.g. `0.4.72+7a8a1d68 [20260905065403]`. A missing `+commit` means the binary was built with plain `go build` instead of `make build`; a missing `[build]` means the same |
| A3 | `curl $BASE/api/config` | `agents.list` is a non-empty array |

## B. Route smoke

**Process.** Load each of the 23 routes in a browser with the console open:
`/`, `/agents`, `/audit`, `/agent/bindings`, `/agent/skills`, `/agent/cards`,
`/channels`, `/config`, `/config/raw`, `/devices`, `/logs`, `/mcp`,
`/mcp/servers`, `/memory`, `/models`, `/modules`, `/network`, `/providers`, `/report`,
`/system`, `/task-models`, `/setup`, `/status`.

**Expected.** Each renders substantive content (>40 characters of text) and logs
**no console errors**. A blank page or a red console entry is a failure.

## C. Shell and navigation

| ID | Process | Expected |
|---|---|---|
| C1 | Look at the sidebar | Contains Chat, Agents, Models, Channels, Services. Chat is a direct link (`a[href="/"]`), not a disclosure button |
| C2 | Look at the sidebar footer | Shows `<product name> v<version>` |
| C3 | Click the **Models** sidebar entry, then the **Models** link beneath it | The entry is a disclosure control (`aria-expanded`), not a link. It expands, and the link navigates to `/models` without a full page load |
| C4 | `curl -o /dev/null -w '%{http_code}' $BASE/no-such-route` | `200` — unknown paths fall through to the SPA |
| C5 | On every route in the suite's list, set the window to 1100×420 and compare each clipping `<main>`'s scroll height with its visible height | No page has content below the frame that cannot be scrolled to: each page scrolls inside its own area |

## D. i18n integrity

| ID | Process | Expected |
|---|---|---|
| D1 | Load all 23 routes; scan the rendered text and every `aria-label`, `title` and `placeholder` for anything shaped like a translation key (`pages.…`, `navigation.…`), skipping the log viewer itself (`role="log"`) because log lines legitimately name config keys such as `agents.defaults.models` | None found. i18next renders the key verbatim when a lookup fails, so a leaked key is the only visible symptom of a broken locale |

## E. Chat and WebSocket auth

The chat socket is authenticated by the login session cookie, which the browser
attaches on its own. No token is fetched or sent by the page.

| ID | Process | Expected |
|---|---|---|
| E1 | `curl -b jar $BASE/api/webui/token` | `404`. This endpoint handed the chat token to any peer inside the CIDR allowlist, which made the `/webui/ws` gate no gate at all; it was removed with the login and must not come back |
| E2 | Load `/`, inspect the WebSocket the page opens, then **anonymous** `curl -o /dev/null -w '%{http_code}' $BASE/webui/ws` | The socket URL is `ws(s)://<page host>/webui/ws?session_id=…` — the page's own origin, **no `token=` in the URL** (a query-string token is recorded by proxies, access logs, Referer headers and browser history) and **no subprotocols**. The anonymous request is `401`: the cookie is the gate |
| E3 | Load `/` and wait ~2s | Chat does not report "disconnected" or a connection error |

## F. Agents — autosave and list realignment

Creates an agent called `e2e-probe` and deletes it at the end; F11, F12, F14, F15 and F16 each create a second one (`e2e-msg`, `e2e-wrk`, `e2e-cls`, `e2e-tm`, `e2e-note`) through the API and remove it again, F17–F20 share one (`e2e-code`) that F17 creates and F20 removes whatever the outcome, and F21–F25 share one (`e2e-kb`) that F21 creates and F25 removes whatever the outcome.

| ID | Process | Expected |
|---|---|---|
| F1 | `/agents` → **Add Agent** → ID `e2e-probe` → **Add** | The agent appears in `GET /api/config` |
| F2 | Select it, set **Temperature** to `0.77`, wait ~2s | `temperature: 0.77` persisted. Saves are debounced ~600 ms; reading back immediately will race |
| F3 | Under **Internal tools**, toggle the `time_now` checkbox, wait ~2s | `tools` persisted with `time_now` added (or removed, if it was on) **and** `temperature` is still `0.77`. The second save must not clobber the first |
| F4 | Select `e2e-probe`, note its temperature; select another agent, note its temperature | `e2e-probe` shows `0.77`; the other agent does not. Adding an agent re-sorts the list and shifts every index, so the edit buffers must follow. **Select agents by their displayed name** — the rail shows `name`, falling back to `id` |
| F5 | Under **Fusion services** on the `e2e-probe` card, tick the first listed service, wait ~2s; tick it again, wait ~2s | `mcp_tools` gains the service name on the first tick and loses it on the second; the earlier edits are untouched. Skipped when the instance defines no Fusion service (`GET /api/agents/tools` has no `fusion_services`) |
| F6 | With `e2e-probe` selected, look for a separate shell switch under Tools; find the `shell_exec` box under **Internal tools** and hover its warning icon; tick it, wait ~2s; untick it, wait ~2s | There is no separate shell switch. The `shell_exec` row is unticked for a new agent and its warning icon's hover text is "Full access to this app's account". `tools` gains `shell_exec` when it is ticked and loses it when unticked; every other `tools` entry and the earlier edits are unchanged. Naming it is the only way to grant `shell_exec`: `"*"` does not include it |
| F7 | Open `/agents`, leave through the **Check up** sidebar link, come back through the **Agents** sidebar link (no reload) | The rail lists the agents and the page does not say "No agents yet". A return visit mounts the page with its data already cached; it used to seed its list only when a new fetch landed, so the cached list never showed until a browser reload |
| F8 | Through the API, set `e2e-probe`'s models to a CLI model whose `extra_args` carries the CLI's bypass flag while that provider's "Allow CLI to bypass restrictions" is off (skip with a note when no such model exists); select `e2e-probe` on `/agents` | Under **Models** one line per CLI reads "`<CLI>` is not allowed to bypass its restrictions." followed by an **Allow it** link to the Providers page |
| F9 | Through the API add twenty temporary enabled models; select an agent, open **Add model…**, scroll the list with the wheel twice; remove the models again | The list shows a scrollbar (Radix hides it by default, which made a long list look cut off), scrolls, does not jump back, and the popup keeps its height throughout. In Radix Select's item-aligned mode the popup grows and the scroll position is rewritten on every scroll event, which on a phone flickers and snaps back to the top on release; every select uses popper mode |
| F10 | With `e2e-probe` selected, click the trash button in the card header, then **Cancel** in the confirmation dialog, wait ~2s | The dialog closes, `e2e-probe` is still in the rail and in `GET /api/config`, with `temperature` still `0.77`. Cancel must change nothing |
| F11 | Create a throwaway agent `e2e-msg` through the API with `subagents.models` set to an enabled model; select it on `/agents` and under **Agent interaction** tick the first other agent (by its displayed name), wait ~2s; remove `e2e-msg` through the API | `subagents.allow_agents` is exactly that agent's id and `subagents.models` is unchanged: the box writes one key of the block and keeps the rest. Skipped when there is no other agent or no enabled model |
| F12 | Create a throwaway agent `e2e-wrk` through the API with `subagents.allow_agents: ["e2e-wrk"]`; select it on `/agents` and under **Sub-Agent models** pick an enabled model from **Add sub-agent model…**, wait ~2s; then click that entry's **Remove** button, wait ~2s; remove `e2e-wrk` through the API | After the add, `subagents.models` is exactly `[that model]` and `subagents.allow_agents` is unchanged; after the remove, `subagents.models` is absent and `allow_agents` is still unchanged: the box writes one key of the block, drops it when empty, and keeps the rest. Skipped when there is no enabled model |
| F13 | With `e2e-probe` selected, click the trash button in the card header, then Delete in the confirmation dialog | The agent is gone from `GET /api/config` |
| F14 | Create a throwaway agent `e2e-cls` through the API with `models` set to one enabled model (not a person's); select it on `/agents` and turn on **Allow classifiers**, wait ~2s; turn it off, wait ~2s; remove `e2e-cls` through the API | After turning it on, `classifiers` is `{enabled: true, model: <the first model in task_models.classify>}` and a **Classifier model** selector is shown; after turning it off, `classifiers` is absent, the selector is gone and `models` is unchanged. Skipped when there is no enabled model or Classification is empty |
| F15 | Create a throwaway agent `e2e-tm` through the API with `models` set to one enabled model (not a person's); select it on `/agents` and tick **Images** under **Allow task models**, wait ~2s; untick it, wait ~2s; remove `e2e-tm` through the API | After ticking, the box is checked and the agent's `task_models` is `{image: true}`; after unticking, the box is unchecked and `task_models` is absent. Skipped when there is no enabled model |
| F16 | Create a throwaway agent `e2e-note` through the API with `allowed_folders: [{path: "/tmp"}]`; select it on `/agents`, type `inbound audio notes` into the folder's **Note** box, wait ~2s; reload `/agents` and select it again; remove `e2e-note` through the API | `allowed_folders` is exactly `[{path: "/tmp", note: "inbound audio notes"}]`, and after the reload the **Note** box shows the note |
| F17 | Create a throwaway agent `e2e-code` through the API with `tools: ["time_now"]`; select it on `/agents` and click **Coding tools** beside **Default tools** under Internal tools, wait ~2s | `tools` is `time_now` plus the twelve coding tools: `file_list`, `file_glob`, `file_read_lines`, `file_search_lines`, `file_edit_lines`, `file_insert_lines`, `file_delete_lines`, `file_edit`, `file_write`, `shell_exec`, `agent_spawn`, `session_todo` |
| F18 | Set `e2e-code`'s `tools` through the API to `["time_now", "web_fetch", "file_*", "agent_spawn"]`; on `/agents` click **Coding tools**, wait ~2s; click it again, wait ~2s | After the first click `tools` is exactly `["time_now", "web_fetch", "file_*", "agent_spawn", "shell_exec", "session_todo"]`: nothing is removed, `file_*` already grants the file tools and only `shell_exec` (granted only by name) and `session_todo` are added. The second click changes nothing and no entry is listed twice |
| F19 | With `e2e-code` selected, untick the `shell_exec` box, wait ~2s; reload `/agents`, select `e2e-code`, tick `shell_exec`, wait ~2s | After unticking, `tools` has no `shell_exec` and the other entries are unchanged; after the reload the box is unticked, and ticking it saves `shell_exec` again |
| F20 | Set `e2e-code`'s `tools` through the API to `["time_now"]`; on `/agents` click **Default tools**, wait ~2s; remove `e2e-code` through the API | `tools` is the default set, which does not include `shell_exec` |
| F21 | Create a throwaway agent `e2e-kb` through the API with `tools: []`; select it on `/agents`, turn on **Allow knowledge bases**, wait ~2s; reload `/agents`, select it, turn the switch off, wait ~2s | After turning it on, `knowledge` is `{enabled: true}` and after the reload the switch is on; after turning it off, `knowledge` is absent |
| F22 | With `e2e-kb` selected (switch off), click **Add knowledge base**, type `e2e-ref` as **Name** and `/tmp` as **Folder**, wait ~2s | `knowledge` is `{enabled: false, shared: [{name: "e2e-ref", path: "/tmp"}]}`, and the list says "Not used: knowledge bases are off for this agent." |
| F23 | Reload `/agents`, select `e2e-kb`; tick **Allow writing** on the row, wait ~2s; turn on **Allow knowledge bases**, wait ~2s | After the reload the row shows `e2e-ref` and `/tmp`; the saved entry gains `write: true`; with the switch on the "Not used" note is gone and `knowledge.enabled` is true with the entry kept |
| F24 | Click **Add knowledge base** again, type `e2e-ref` as **Name** and `/var/tmp` as **Folder**, wait ~2s | The save is refused: the list shows "e2e-kb has more than one shared knowledge base named "e2e-ref"." and the saved `knowledge.shared` still holds the one entry |
| F25 | Reload `/agents`, select `e2e-kb`, click **Remove knowledge base** on the row, wait ~2s; remove `e2e-kb` through the API | After the remove, `knowledge` is `{enabled: true}` with no `shared` |

## G. System page

The Config page was split: listeners are on **Network** (group R), everything
else is on **System**. `/config` still works and lands on `/system`;
`/config/raw` is unchanged.

| ID | Process | Expected |
|---|---|---|
| G1 | Load `/system` | Sections Agent defaults, Context management, Runtime, Backup and Devices all render, and the **Your name** field (`operator.name`) is present; there is **no** listener section (no *Allowed network CIDRs*) — a second writer of `gateway.*` here would fight the Network page. No console errors |
| G2 | Note the current **Backup destination**, change it to `/tmp/e2e-probe-backup`, wait ~2s | The new value is in `backup.dest` |
| G3 | Restore the original value, wait ~2s | `backup.dest` matches what G2 recorded |
| G4 | Load `/config/raw` | The configuration document renders |
| G5 | Load `/config` | The browser lands on `/system` and the System page renders (Backup section present), no console errors |
| G6 | Note `classifiers.limits.min_every_seconds` (absent = blank), set **Shortest run interval (seconds)** in the Classifiers section to `77`, wait ~2s, then put the original back (blank if it was absent), wait ~2s | The field shows the default `15` as its placeholder; after the edit the config holds `77`; after the revert it matches the original (key absent if it was absent) |
| G7 | Note `task_models.echo_transcription` (absent = off), open `/task-models`, click **Echo transcription**, wait ~2s, click it again, wait ~2s | After the first click the config holds the opposite value; after the second it matches the original |
| G8 | Note `task_models.image`; when it is empty, add the first enabled model on `/task-models` with **Add model to Generate images**, wait ~2s (skipped when there is no enabled model); on the first row of **Generate images** note **Images through** (absent = `chat`), set it to the other value, wait ~2s; set it back, wait ~2s; remove the model again if it was added | After the change the config holds the other `image_api` on that image entry (`chat` saved as absent) and no other list changes; afterwards `task_models.image` matches what was noted |

## U. Task models page

Every check edits `task_models`; the group reads the block (`GET /api/task-models`) first and writes it back at the end. The page has six lists, in this order: **Generate text**, **Generate images**, **Text to speech**, **Transcription**, **Describe images**, **Classification**; each control's accessible name ends with its list (*Move <model> up in Generate text*, *Remove <model> from Text to speech*, *Model to add to Generate images*). Model A is an enabled model not in Generate text — a model whose provider serves speech and has an API key when there is one — and model B another enabled model not in Generate images. A model is added to **Transcription** only when it is such a speech model, so no check can raise the "Speech backend not usable" alert.

| ID | Process | Expected |
|---|---|---|
| U1 | Open `/task-models`; in **Generate text** pick A in **Model to add to Generate text** and click **Add model to Generate text**, wait ~2s; in **Generate images** add A, wait ~2s, then B, wait ~2s | Each gets a row in its own list and leaves that list's **Model to add**, while A is still offered in the other lists; `task_models.text` is the old list followed by A, `task_models.image` the old list followed by A and B, each saved as `{model}` alone, and the other four lists are unchanged. Skipped when A does not exist |
| U2 | In **Generate images**, read the order; click **Move <last> up in Generate images**, wait ~2s; then **Move <last> down in Generate images**, wait ~2s | The list's first **Move up** and last **Move down** are disabled; after Move up the last two are swapped on the page and in `task_models.image`, and `task_models.text` is unchanged; after Move down the order is as read |
| U3 | On A's row in **Generate images**, set **Images through for A** to **Images API**, wait ~2s; set it back to **Chat (image output)**, wait ~2s | **Images through** is shown on every row of Generate images and on no other list; A's image entry is saved with `image_api: images`, while A's entry in `task_models.text` has none; after setting it back the image entry is `{model}` again (`chat` saved as absent) |
| U4 | In **Text to speech**, add A, wait ~2s; fill **Voice for A** `alloy` and **Format for A** `mp3`, wait ~2s; clear the Format, wait ~2s; click **Remove A from Text to speech**, wait ~2s | Voice and Format are shown only on Text to speech rows; A's tts entry is `{model, tts_defaults: {voice: alloy, format: mp3}}`, then `{voice: alloy}`; after the removal `task_models.tts` is as it was before U4 |
| U5 | Read the placeholder of **Text in results (characters)**; type `1234`, wait ~2s; type `12a`, wait ~2s; clear it, wait ~2s | Placeholder is `defaults.result_text_chars` (8000); `1234` is saved; `12a` shows *Enter a whole number, or leave it blank.* and saves nothing; blank saves the default (key absent) |
| U6 | Type `4321` in **Text in results** and at once click the **Models** link, wait ~2s; put the original value back through the API | `result_text_chars` is `4321`: an edit still waiting for its save is saved when the page is left |
| U7 | Turn **Echo transcription** on; when **Transcription** is empty and A is a speech model, add A to Transcription, wait ~2s, remove it, wait ~2s; put echo back through the API | *No model in Transcription, so nothing is transcribed.* is shown exactly while echo is on and Transcription is empty; the empty Transcription list says *No models. Voice messages are not transcribed.* |
| U8 | Create a throwaway agent `e2e-tmk` through the API with one enabled model and no tools; select it on `/agents`; read **Allow task models**; tick its four boxes, ~2s apart; when one of the four lists is empty, add A to it through the API (with a voice when the list is Text to speech), reload `/agents`, select `e2e-tmk` again, then take A off; remove `e2e-tmk` | Each kind whose list is empty has the note *No model in <list>. Add one on Task models.* (Generate text, Generate images, Text to speech, Transcription) linking to `/task-models`, and only those; *Needs the agent_spawn tool.* is shown; the Classification note is shown exactly when Classification is empty; after the ticks `task_models` is `{text, image, tts, stt}` all true; with A in the list that kind's note is gone |
| U9 | `GET /api/report/assessment`; when **Describe images** is empty, add A to it through the API, read it again, then take A off; load `/report` | **Speech to text** reads *No model in Transcription.* exactly when Transcription is empty and **Vision** reads *No model in Describe images.* exactly when Describe images is empty, whatever the other lists hold; with A in Describe images the Vision row no longer says so, and it does again after A is taken off; the Check up page shows the rows the API lists, no console errors |
| U10 | Click **Remove A from Generate text**, **Remove A from Generate images** and **Remove B from Generate images**, ~2s apart | The rows are gone and every list is as it was before U1 |
| U11 | Open `/task-models` in a window 420 px high; scroll the page's content to the bottom | The **Settings** card comes fully into view (the content has its own scroll area), and the cards start at least 8 px right of the sidebar |

## R. Network page

Everything about listeners: the WebUI's HTTP and HTTPS listeners, the
certificate, the IP allowlist, the device listener and the read-only
MCP host address. `GET /api/tls` reports the listener and certificate state;
`POST /api/tls/validate` loads a certificate/key pair without saving it;
`POST /api/tls/regenerate` replaces the self-signed certificate. General fields
autosave like the rest of the WebUI, each change as a `PATCH /api/config`
carrying only the field that changed (text ~0.6 s after the last keystroke, a
radio or checkbox at once); the certificate has its own buttons. A change to a
bound address, port, the HTTPS mode or device TLS shows a **Restart required to
apply changes.** banner with a **Restart now** button (`POST /api/system/restart`).
R8 and R10 write (see *Before you start*); R8 needs HTTPS on. R15 types into
a field but is refused before anything is sent. Nothing in this group clicks
**Restart now**.

| ID | Process | Expected |
|---|---|---|
| R1 | Load `/network` | Every control is present, once: HTTP **Port** and **Scope** radios (*Localhost only (default)* / *Network*), HTTPS **Listen on** radios (*All interfaces (default)* / *Localhost only* / *Off*), **HTTPS port**, **Hostname / external URL**, **Extra certificate names**, the certificate card with its *Self-signed (default)* / *External certificate* choice, **Allowed network CIDRs**, **Never locked out** and **Trusted proxies**, the device listener's **Protocol** radios (*ws (unencrypted)* / *wss (HTTPS)*), scope radios, port, **External address**, CIDRs and **Auto-approve pairings** switch, the MCP **Listen address** and the address list. There is no Save button. Eleven radios in all. No console errors |
| R2 | Compare the HTTP **Scope** radio and **Port** with `gateway.host` / `gateway.port` | *Network* is selected when the host is `0.0.0.0` (or any non-loopback address), *Localhost only* otherwise; the port field shows `gateway.port` (18790 by default). A warning line under *Network* reads *Exposing plain-text HTTP to the network is not recommended.* |
| R3 | Compare the HTTPS **Listen on** radio and **HTTPS port** with `gateway.tls.mode` / `gateway.tls_port` | Exactly the configured mode is selected (`all` when unset); the port field shows `gateway.tls_port` (18443 by default) |
| R4 | Compare **Hostname / external URL** with `gateway.external_url` | Equal (blank when unset) |
| R5 | `curl -b jar $BASE/api/tls`, then read the certificate card | With `certificate.present`, the card shows source, subject, names, expiry and the **SHA-256 fingerprint**, equal to the API's; otherwise it reads *Certificate not generated* and shows no fingerprint |
| R6 | Click *Self-signed (default)*, then *External certificate* | Under Self-signed: no path inputs, a **Regenerate certificate** button. Under External: **Certificate file** and **Private key file** inputs and a **Save certificate** button, no Regenerate |
| R7 | Under External, enter `/nonexistent/e2e-probe/fullchain.pem` and `/nonexistent/e2e-probe/privkey.pem`, **Save certificate** | An inline error with the server's reason (`POST /api/tls/validate` answered 400). `GET /api/config` → `gateway` is byte-for-byte what it was before: nothing was saved |
| R8 | With a self-signed certificate and HTTPS on, click **Regenerate certificate** (skip with a note otherwise) | The fingerprint shown changes, and `GET /api/tls` reports the new one |
| R9 | Read the **Addresses** card | Lists `urls.localhost`, every `urls.http[]` and every `urls.https[]` from `GET /api/tls` — exactly what to open. Each plain-HTTP network address, and nothing else, carries a warning triangle whose hover text is *Plain-text HTTP exposed to network.*, except behind a proxy (`behind_proxy` in `GET /api/tls`), where none is marked. No Docker bridge address (`172.17–31.x.0.1`) is listed. With HTTPS off it says Agency is reachable from this host only |
| R10 | Note `gateway.tls_port`; set **HTTPS port** to the next free number and wait for *Saved ✓*; then set it back and wait for the save | After the first save a banner reading exactly **Restart required to apply changes.** appears with a **Restart now** button beside it (do **not** click it) and `gateway.tls_port` holds the probe value; after the second save the config holds the original again. The banner is expected to stay: the running listener still differs until a restart. The step expects no banner before it starts |
| R11 | Compare **Allowed network CIDRs** with `gateway.allowed_cidrs` | One entry per line, in order (empty for loopback only) |
| R12 | Compare the **Device listener** section with `channels.device` | The **Protocol** radio (*ws (unencrypted)* / *wss (HTTPS)*) is the first control of the section and shows `tls` (*wss* exactly when `true`); the scope radio matches `host` (loopback ↔ *Localhost only*), the port field shows `port` (18791 by default), the **External address** field shows `external_url` without its scheme |
| R13 | Read the **MCP host** section | The listen address equals `mcp_host.listen` (`127.0.0.1:5911` by default) and is rendered as text, not an input: Agency refuses any non-loopback address, so there is nothing to edit here |
| R14 | Compare the **Protocol** radio with `channels.device.tls` | Two options; *wss (HTTPS)* is selected exactly when `tls` is `true`, *ws (unencrypted)* otherwise, a missing key reading as ws. Its hint is the one sentence *Devices connect to one port, plain or with the WebUI certificate.* |
| R15 | Compare **External address** with `channels.device.external_url`, then type `wss://e2e-probe.invalid:18791` and wait for the save delay | The field shows the stored value as `host[:port]`: no `https://`, `http://`, `wss://` or `ws://` and no trailing slash (blank when unset). The typed URL is refused under the field with *Enter a host name or IP address, with an optional :port.* and `channels.device.external_url` is unchanged: nothing was sent. Leaving the page discards the typed value |
| R16 | Compare **Never locked out** with `gateway.lockout_exempt` | One entry per line, in order (empty when unset) |
| R17 | Compare **Trusted proxies** with `gateway.trusted_proxies` | One entry per line, in order (empty when unset) |

## H. Channels

| ID | Process | Expected |
|---|---|---|
| H1 | Load `/channels` | The channel list renders |
| H2 | Load `/channels/slack` | Renders the Slack channel; does not say "not found" |
| H3 | Load `/channels/telegram` | Renders Telegram, with **no Slack content** — proves the page is driven by its route param |
| H4 | In an `allow_from` field, type a value ending in a comma, e.g. `111,` | The trailing comma survives. It used to be eaten: the field resynced from the reparsed array on every keystroke |

## I. Models and providers

| ID | Process | Expected |
|---|---|---|
| I1 | Load `/models` | Lists the models from `GET /api/models`; no console errors and **no error boundary** (the boundary's only fixed text is its **Show error** button) |
| I2 | Load `/providers` | Lists the providers from `GET /api/providers`; no console errors, no error boundary |
| I3 | `/models` → **Add Model**, then Escape | The sheet opens and closes with no console error |
| I4 | Load `/providers` and count the **Configured** / **Not configured** labels | Every card in the API grid carries one. "Configured" is the backend's answer, not a guess from the config: an API key for an HTTP provider, and for a CLI a binary that actually resolves — so a stale path reads *Not configured* and a blank one that resolves reads *Configured* |
| I5 | `/providers` → **Add Provider** → open the wire-protocol picker | No `*-cli` protocol is offered. A CLI is added by its switch in the **Local CLI agents** section; building one by hand here would produce a provider the section does not show and the grid filters out |
| I6 | Load `/providers` and count the rows in **Local CLI agents** | One row and one switch per supported CLI from `GET /api/system/clis`, whether or not the binary is installed. A CLI the host lacks is greyed out and says so — hiding it would look like Agency does not support it. Every **configured** row shows its model count (`1 of 1 model on`, `3 of 3 models on`), including CLIs with a single model: printing it for some and not others reads as a fault |
| I7 | Compare the provider cards against `GET /api/providers` | The grid holds only the non-CLI providers. CLI providers appear in the section above and nowhere else: one CLI is one thing to the person using it, and showing it twice under two controls is what made it confusing |
| I8 | Load `/providers` and read a CLI row | **Args:** lists the whole command line in invocation order — the provider's own flags (`-p --output-format json`), the permission flags (`--dangerously-skip-permissions`, `--yolo`), whatever the models add, then the stdin marker. Not just the configured part: someone asking what Agency runs on their machine is owed all of it, and some of it auto-approves tool use |
| I9 | `/providers` → edit a configured CLI from its row (skip with a note when none is configured) | The sheet offers the Command field and **no** advanced section. Proxy, `strict_compat`, `require_reasoning_content`, `no_parallel_tool_calls` and `response_format_json` are HTTP wire knobs the CLI factory never reads; shown here they were controls that did nothing, and an off switch reads as a feature available but disabled — which is how `response_format_json` came to look like the reason a CLI was not returning JSON. It always does: `--output-format json` is in the argv, not the config |
| I10 | With a CLI provider configured (`GET /api/system/clis` has a `configured` row; skip with a note otherwise), load `/providers` and `/models` | Both render with the CLI row present, no console errors and no error boundary. A CLI row carries argument lists the server encodes as `null` when empty (`required_args`, `bypass_args`, `extra_args`); spreading one used to throw *Spread syntax requires …iterable* straight into the boundary |
| I11 | With a CLI provider configured (skip with a note otherwise), load `/providers` and find the **Allow CLI to bypass restrictions** checkbox on every configured CLI row | The checkbox is present for each configured CLI and its state equals that provider's `bypass_restrictions` from `GET /api/system/clis` — off unless the operator ticked it. It is the only control that lets a CLI run with its permission-bypass flag, so it must never be missing or show the wrong state |
| I12 | Find a model whose `request_timeout` is above `turn_timeout` in `GET /api/models` (or add a disabled temporary one with `turn_timeout + 60` and remove it afterwards); on `/models` click its **Edit model** button, open **Advanced options**, click the **Turn timeout** link in the note under Request timeout | The note reads *Limited to <duration> by the Turn timeout.* The link lands on `/system#turn-timeout` with the **Turn timeout** field scrolled into view and showing the server's `turn_timeout`; no console errors. The link arrives before the System page has loaded, so the page scrolls to the field itself |
| I13 | `curl -b jar $BASE/api/system/clis/registration`, then load `/providers` and read each CLI row's tool server line, waiting for it to leave **Checking** | One line per CLI with the label for its `state`: **Registered**, **Not registered**, **Registered to a different address** (with that `address` beside it), **CLI not installed**, **Not checked** or **Tool server is off** (a link to `/mcp/config`). The button reads **Replace** for a different address and **Register tool server** otherwise, and is disabled exactly for **CLI not installed** and **Tool server is off**. The button is **not pressed**: it would change the real CLIs' own configuration on the test machine; `cli-agents-section.test.tsx` and the Go tests cover it |

## J. Devices

| ID | Process | Expected |
|---|---|---|
| J1 | Load `/devices`, and read `GET /api/devices/pair` and `GET /api/devices` | Renders, no console errors; the **Pair a device** card says **Devices will connect to** followed by the response's `connect_url` (for example `wss://ops42.example.com:42330`). Under **Paired devices**, every device in `devices[]` has a **User** field (`device-user-<device_id>`) next to its **Assistant** control, showing `user_name` or, when that is empty, `user_default` (the admin's username) or the device's name as its placeholder; none is blank with no placeholder. Its hint is the one sentence *The name the assistant is told this device's messages come from.* Every device also has an **Assistants** control with two radios, **All** (`device-agents-all-<device_id>`) and **Selected** (`device-agents-selected-<device_id>`); **Selected** is checked when the device's `allowed_agents` is non-empty, else **All**. Nothing is changed. (not exercised when no device is paired) |
| J2 | Request `/api/devices`, `/api/devices/pending` and `/api/devices/pair` concurrently, 12 times | No `5xx`. These share one SQLite store; opening it per request used to lose a WAL-conversion race and return an intermittent 500 |

The client address shown after a pending request's name (`remote_ip` from
`GET /api/devices/pending`, rendered as `Rabbit R1 · from 203.0.113.5`) needs a
device asking to pair, so it is not checked here; `devices-page.test.tsx`
covers it.

## K. Logs, MCP, memory, task models, report

| ID | Process | Expected |
|---|---|---|
| K1 | Load `/logs` | Shows log lines |
| K2 | Load `/mcp` and `/mcp/servers` | Both render, no console errors |
| K3 | Load `/memory` and `/task-models` | Both render, no console errors |
| K4 | Click **Check up** in the sidebar (below the groups) | `/report` renders with the heading **Check up**, an identity line starting `<product name> <version>` and naming the platform (`… on <host>`), a table with the headers **Action / Item / Status** and at least one row, and below it a **Full report** button whose `href` is `/api/report/pdf`; no console errors |
| K5 | `GET /api/report/pdf` | 200, `Content-Type: application/pdf`, `Content-Disposition: inline; …`, body starts with `%PDF-` |
| K6 | `POST /api/mcp/servers/no-such-server/reconnect` | 404 with a JSON `error` (the Reconnect button on `/mcp/servers` calls this for the selected server) |
| K7 | `GET /api/gateway/alerts` | 200 with a JSON `logs` array (the operator alerts log; the Logs page shows it when its source selector is set to Alerts) |
| K8 | `GET /api/report/assessment` | 200, `Cache-Control: no-store`; JSON `identity` with `name` (the product name), `version`, `build`, `platform`, `generated_at`, and a non-empty `assessment` array of `{action: bool, item, status}` — the PDF's security assessment rows in order. No credential-shaped value (`sk-…`, `xoxb-`, `xapp-`) anywhere in the body |
| K9 | `curl -b jar $BASE/api/task-models`, then load `/task-models` and read it **before clicking anything** | Six sections in order (**Generate text**, **Generate images**, **Text to speech**, **Transcription**, **Describe images**, **Classification**), each with one row per entry of its list (`task_models.text` … `task_models.classify`), in that order, and a *No models.* line exactly when the list is empty. A row is marked *<model>'s provider can't do this.* exactly when that model has `support` `"no"` for that list's use in `models[]`. Nothing may be saved by loading the page |
| K10 | Open `/agent/bindings`, then click through the sidebar: **Services** → **MCP** → **Servers**, then **Config**, then **Network**, then **System**, reading each page before clicking anything on it | `/mcp/servers` lists every server in `tools.mcp.servers` (from `GET /api/config`) and shows *No external servers configured.* only when there are none; `/mcp/config` shows `mcp_host.listen` in **Listen Address** and `mcp_host.enabled` on **Enabled**; `/system` shows `backup.dest` in the backup destination and `agents.defaults.max_tokens` in **Max tokens**. Reached this way the config query is answered from the browser cache, and the three pages used to keep their empty defaults, which the next edit then saved over the real configuration |
| K11 | `GET /api/system/clis`, `GET /api/system/clis/registration` and `GET /api/report/assessment` | One **Tool server (<CLI label>)** row per CLI whose switch is on (`enabled`), and no other: status *Registered.*, *Not registered.*, *Registered to a different address: <address>.*, *CLI not installed.*, *Not checked.* or *Tool server is off.* as the registration state says, linked to `/mcp/config` when the tool server is off and to `/providers#cli-agents` otherwise. Read only |
| K12 | `GET /api/modules`, then open `/agents` and click **Services** → **Modules**. Click the first module's switch, read `GET /api/modules` and `GET /api/report/assessment`, then click the switch again | `/modules` renders with the heading **Modules** and one row per module of the API, each with its name, its description and a switch that matches `enabled`. After the first click the switch and the API both report the other state and the Check up row **Module: <name>** starts "Off" (or "On"); after the second both are back. No console errors. The runner puts every switch back as it was read, even when a step fails |

## L. Setup wizard

| ID | Process | Expected |
|---|---|---|
| L1 | Load `/setup` and walk Welcome → Network → Provider → Model → Agent → Review. Set a port, pick a CLI provider, name the agent `Alice` | Each step advances. Choosing a CLI provider hides the API-key field and enables **Next**. The Review step reports the provider, model and agent name chosen |
| L2 | Do **not** click Finish | No new agent appears in the configuration |

## M. API surface

| ID | Process | Expected |
|---|---|---|
| M1–M11 | `curl -b jar -o /dev/null -w '%{http_code}' $BASE<path>` for `/api/system/version`, `/api/config`, `/api/models`, `/api/providers`, `/api/agents/tools`, `/api/skills`, `/api/devices`, `/api/devices/pending`, `/api/auth/status`, `/health`, `/ready` | All `200`. `/ready` returning 503 after startup means the readiness flag was never set |
| M90 | `curl -b jar $BASE/api/config` and search for credentials | Every `api_key` is masked. The login gates `/api/*`, but a credential in this response would still sit in the browser's memory, devtools and any proxy log for the signed-in session — masking is defence in depth, not a substitute for the login |

## N. Memory curation

Creates a domain called `e2e-probe` in the first memory store, works inside it,
and deletes it at the end; N17 imports a domain called `e2e-keywords` and
deletes it again. Nothing outside those domains is touched.

| ID | Process | Expected |
|---|---|---|
| N1 | `curl $BASE/api/memory` | At least one cognitive-memory database is listed. An install with none skips the rest of the group |
| N2 | `POST /api/memory/{id}/domains` with `{"name":"e2e-probe"}` | `201`, and the response carries the new domain id |
| N3 | `POST /api/memory/{id}/domains/{domain}/memories` with a fact | `201`, `origin: "user"` and `confidence: 1`. That origin is the one piece of provenance that is verifiable rather than the model's self-report, and nothing could write it before this existed |
| N4 | Post a memory with `"type":"observation"` | `400`. Type decides whether a memory is in the prompt at all, so an unrecognised one must be refused, not coerced |
| N5 | `PATCH` the memory to `{"type":"event"}` | `200` and the type changes. This is the correction the page exists for |
| N6 | `PATCH` it to `{"status":"retired"}`, then read the store with and without `?include_retired=1` | Absent by default, present with the flag. If a retired memory cannot be seen it can never be restored |
| N7 | `PATCH` it back to `{"status":"active"}` | `200`, status active |
| N8 | Add two more, then `POST /api/memory/{id}/bulk` with `retype` to `operational` over all three | `200` and `changed` equals the number sent. Bulk is on the critical path: a production store can hold hundreds of near-identical recurring notes |
| N9 | `POST` a bulk `retire` over one good id and `hNOPE` | `200`, `changed: 1`, and `failed` names `hNOPE`. One bad id must not abort a batch of hundreds |
| N10 | `GET /api/memory/{id}/export`, then `POST` the body back to `/import?mode=merge` | The export is YAML carrying `format_version`, and merge-importing it creates **0** memories — the same document imported twice must change nothing |
| N11 | Load `/memory`, click the probe's store in the sidebar | The `e2e-probe` domain renders with its 3 memories, no console errors |
| N12 | Open the type dropdown on the first row and pick `preference` | The **stored** type changes, read back from the API. Steps 2–10 drive the API; from here the checks drive the page, because a control can be wired correctly and still not work — the type picker is a portalled listbox and jsdom is not a browser |
| N13 | Tick the checkbox in the **domain header**, then use **Change type…** on the bar that appears | The bulk bar is absent with nothing selected; the header checkbox selects every memory in the domain, and the bar retypes them all. Retyping a domain of several hundred entries one row at a time is not a job anyone starts, which is what made the bulk actions much less useful than they looked |
| N14 | **Add memory** on the domain, type some text, **Add** | The memory is in the store with `origin: "user"` |
| N15 | Retire a row, then click **Show retired** | It disappears from the default view and comes back behind the toggle. Without that it could never be restored |
| N16 | `DELETE /api/memory/{id}/domains/{domain}` | `204`, and the probe domain is gone even with `include_retired=1` |
| N17 | Merge-import a domain `e2e-keywords` with `keyword_triggers`, `auto_keywords` and `blocked_keywords` set, open `/memory` on that store, then delete the domain | The card shows three labelled lines, **Keywords**, **Keywords added automatically** and **Blocked keywords**, each with its own list, and no editable field. All three decide whether the domain loads, so the operator must be able to tell them apart |

## O. Status page

| ID | Process | Expected |
|---|---|---|
| O1 | `curl $BASE/api/system/status` | `200`, carrying `version`, `uptime`, `pid`, `memory_bytes` and `agents`. `memory_bytes` is resident set size — between 1 MB and 2 GB. A gigabyte-scale figure means `VmSize` was read instead of `VmRSS`, which for a Go process counts over a gigabyte of reserved address space |
| O2 | Compare the counts against `GET /api/config` | `agents` matches what the configuration lists. `models` counts only **enabled** models, and `providers` only **configured** ones, so neither equals the length of its config list |
| O3 | Load `/`, click **Status** in the sidebar | The link is in the sidebar **footer** — below the collapsible groups, so it is reachable without opening a disclosure — and navigates to `/status` with no console errors |
| O4 | Load `/status` | The memory, assistants and uptime tiles all render live figures; memory reads as a size with a unit |
| O5 | Load `/status` and read the lower detail box | It carries a **Compiler** line (`go1.27.1`) and an **Environment** line (`Ubuntu 24.04.4 LTS on amd64`, falling back to `linux on amd64` on a host that publishes no name). The memory tile shows one figure — no Go heap: the heap is a subset of RSS and a diagnostic detail, and this page reports how big the process is |
| O6 | Compare `providers` from `GET /api/system/status` against the `ready` flags in `GET /api/providers` | The two agree. Both read one backend rule — an API key for HTTP providers, a binary that actually resolves for CLI ones — so a mismatch means one surface went back to guessing from the config. Any CLI provider that is `ready` with no `command` set reports the binary it resolved to |

## P. Authentication

The login page, the refusals, the session, and sign-out. P1, P2, P5, P6, P7, P8 and P9
run in browser contexts of their own so the suite's session is untouched; P2
records one failed login, which the limiter forgets on the next success (P5).

Sessions live in memory on the server, so a restart of Agency forgets them all.
P6 and P7 stand in for that by deleting the session cookie in the browser
context: the page must return to the login page, not show an error, and the
chat socket must stop reconnecting. The banner shown while Agency itself
is down (*Connection lost. Reconnecting…*) cannot be exercised against the live
dev instance without stopping it; it is covered by unit tests only
(`connection-banner.test.tsx`, `auth-redirect.test.ts` and
`agency-chat-controller.test.ts` under `web/frontend/src`).

| ID | Process | Expected |
|---|---|---|
| P1 | In a fresh browser (no session), load `/agents` | Redirected to `/login?next=%2Fagents`. The card shows the logo, its heading (read by screen readers, not shown) is the product name (not "Sign in"), and the browser tab shows it as the title; the card shows the **Username** and **Password** fields and a **Sign in** button, and does **not** carry the line *Use the admin account created on the server*; no console errors. The frontend gate remembers where the visitor was going, so a bookmark still works after signing in. (With no admin account the same page instead reads **No admin account** and tells you to run `<binary_name> admin` on the server) |
| P2 | On `/login`, enter the right username with a wrong password, **Sign in** | The form stays on `/login` and shows **Invalid username or password.** — one message for a bad username and a bad password alike, so the form never confirms which half was right. `GET /api/auth/status` from that browser still says `authenticated: false` |
| P3 | **anonymous** `curl -i $BASE/api/config` | `401` with a JSON `error` (`authentication required`, or `no admin account` with a `<binary_name> admin` hint) and **no configuration in the body** |
| P4 | `curl -b jar $BASE/api/auth/status` | `{"configured":true,"authenticated":true,"username":"<admin>"}` — the username is the one that signed in |
| P5 | Sign in in a second browser, open `/agents`, click **Sign out** in the sidebar (below **Check up**) | The browser lands on `/login` with the form showing. From that browser `GET /api/auth/status` is `authenticated: false` and `GET /api/config` is `401`: the session ended on the server, not just in the browser |
| P6 | Sign in in a second browser, open `/agents`, delete the session cookie (DevTools → Application → Cookies, or `context.clearCookies()`), then open the **Models** group in the sidebar and click **Models** | The browser lands on `/login?next=%2Fmodels` with the login form showing; no error state (`data-testid=route-error`) is rendered and the only console entry is the browser's own note about the refused (401) request. Signing in returns to `/models` |
| P7 | Sign in in a second browser, open `/` (chat), wait for the socket to open, delete the session cookie as in P6, then close the socket (from the console: the page's WebSocket, or restart Agency) | The page goes to `/login` within a few seconds and stays there: at most one further `/webui/ws` attempt after the redirect, no retry storm, no console errors |
| P8 | In a fresh browser (no session), load `/login`, set the local storage key `agency:theme` to `light` (DevTools → Application → Local storage), set the system colour scheme to dark (DevTools → Rendering → Emulate CSS media feature `prefers-color-scheme`, or Playwright `emulateMedia({ colorScheme })`) and reload; then set the local storage key `agency:theme` to `dark`, the system colour scheme to light, and reload | With `light` saved the page is light (`<html>` has no `dark` class) and shows the logo for light backgrounds (`/logo-light.png`); with `dark` saved the page is dark (`<html class="dark">`) and shows the logo for dark backgrounds (`/logo-dark.png`). A saved theme is used whatever the system says. It is applied by a script in the page's `<head>`, before the app loads, so the login page (which has no theme switch) follows it too; no console errors |
| P9 | In a fresh browser (no session, nothing in local storage) whose system colour scheme is dark (Playwright `colorScheme: 'dark'`), load `/login`; repeat in another fresh browser whose system colour scheme is light | With a dark system the page is dark (`<html class="dark">`) and shows `/logo-dark.png`; with a light system it is light and shows `/logo-light.png`. With nothing saved the page follows the system, and loading it saves nothing: the local storage key `agency:theme` is still unset; no console errors |

## Q. Audit page

`GET /api/audit?kind=…&agent=…&limit=…&before_id=…` returns
`{events, next_before_id, dropped}`, newest first. The page asks for 100 rows at
a time.

| ID | Process | Expected |
|---|---|---|
| Q1 | Open the **Services** group in the sidebar, click **Audit** | The link is under Services and navigates to `/audit` with no console errors |
| Q2 | Load `/audit` | The table renders with the columns **Time, Kind, Actor / agent, Channel, Tool / summary, Outcome, Duration**, no console errors. The suite's own login is an `auth` event, so the trail is never empty by now; an empty state or an error here means events are not being recorded |
| Q3 | Open the **Kind** filter and pick **Auth** | The page requests `/api/audit?…kind=auth…` and every row shown reads **Auth** — the filter is applied by the server, not by hiding rows |
| Q4 | `curl -b jar '$BASE/api/audit?limit=100'`, then load `/audit` | **Load more** is shown when, and only when, the API returned 100 events **and** `next_before_id > 0`. On a fresh instance it is 0 and the button is absent; either way the page and the API must agree |

---

## T. Character cards

Creates a card `e2e-card` and a throwaway agent `e2e-card-agent` through the UI and the API, and removes both at the end.

| ID | Process | Expected |
|---|---|---|
| T1 | Open the **Agents** group in the sidebar, click **Character cards** | The browser is at `/agent/cards` with no console errors |
| T2 | On `/agent/cards`, choose a V3 card file named `e2e-card.json` in **Import** and import it | The row **E2E Card** (`e2e-card`) appears; `GET /api/cards` lists it with `attached_to: []`; the audit log has a **Card import** event |
| T3 | Create `e2e-card-agent` through the API; on `/agents` select it and pick **E2E Card** under **Character card**, wait ~2s | `character_card: "e2e-card"` is in `GET /api/config` for that agent; the Cards page shows the agent under **Used by** |
| T4 | On `/agent/cards`, click **Delete** on `e2e-card` and confirm | The card is still listed and the page shows the server's sentence: `Card "e2e-card" is attached to agent e2e-card-agent; detach it first.` |
| T5 | On `/agents` set the agent's **Character card** back to **None**, wait ~2s; on `/agent/cards` delete `e2e-card` and confirm | `character_card` is gone from the agent, the card is gone from `GET /api/cards`, and the audit log has a **Card delete** event |
| T6 | On `/agents` with `e2e-card-agent` selected, turn on **Allow character card tools**, wait ~2s; turn it off, wait ~2s; remove the agent through the API | `ccv3: true` is written on the first toggle and the key is absent after the second; every other field of the agent is unchanged |

## S. Keyboard

Every step in this group uses the keyboard only: Tab, Shift+Tab, Enter, Space
and Escape. Nothing is clicked.

| Step | Process | Expected result |
|---|---|---|
| S1 | In a fresh browser context open `/login`; Tab to the username field, type it, Tab, type the password, Enter | The session is created and the browser leaves `/login` |
| S2 | Open `/`; Tab until the sidebar entry **Agents** has focus; Enter (expands the group); Tab; Enter | The browser is at `/agents` |
| S3 | On every route in the suite's list, press Tab until the focus order wraps to its first stop | No stop is reached twice before the wrap (no focus trap); every stop paints a focus ring (outline or box-shadow); no stop has `opacity: 0` while focused; at least one control takes focus |
| S4 | On every route, Tab through the whole focus order and read each stop's accessible name (aria-label, aria-labelledby, an associated label, an image's alt, text, title or placeholder) | Every stop has a name. Icon-only controls carry `aria-label`; switches whose visible label sits beside them carry it too |
| S5 | Create a throwaway agent `e2e-kbd` through the API with `subagents.allow_agents: ["e2e-kbd"]` and `archive_days: 30`; on `/agents` Tab to it in the rail, Enter; Tab to the `time_now` checkbox under Internal tools; Space; wait ~2s | `tools` for `e2e-kbd` contains `time_now` in `GET /api/config`, its `subagents` and `archive_days` are unchanged, and every other agent's `workspace`, `subagents`, `memory`, `compression` and `context_eviction` are as before. The page re-sends the whole agent list, so a field it does not show must be written back, not dropped. The agent is removed through the API afterwards |
| S6 | On `/agents` Tab to **Add Agent**, Enter; then Escape | After Enter, focus is in the **Agent ID** field; after Escape the form is gone and nothing was created |

## Recording a run

Note the date, the version string from A2, and the pass/fail of each ID. The
runner prints exactly this and exits non-zero if anything failed.

## When a step fails

Decide first whether the fault is in the **plan** or the **product** — a test
that encodes a wrong assumption is worse than no test. Two examples from this
plan's own history:

- C3 originally clicked the sidebar entry and expected navigation. The entries
  are disclosure controls, so the step was wrong, not the WebUI.
- M11 expected `/ready` to answer 200 and it answered 503 forever. That one was
  the product: nothing ever set the readiness flag.

Fix whichever is genuinely wrong, and keep this document and
`tests/frontend-e2e.mjs` in step.
