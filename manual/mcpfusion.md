# External services through Fusion

Fusion turns a REST API described in a JSON file into tools your agents can call, with each agent signing in to the service on its own.

Agency includes the MCPFusion engine. You describe a service (its address,
how it signs in, and its endpoints) in a file; every endpoint becomes a tool.
Weather services, Microsoft 365, Google Workspace, Trello and similar APIs
are typical.

## Shipped templates

Agency ships ready-made service definitions in the `fusion-templates/`
folder of the data directory (`<AGENCY_HOME>/fusion-templates/`, by default
`~/.agency/fusion-templates/`; `/opt/agency/fusion-templates/` for the Debian
package and a system install). Nothing in that folder is loaded: a template
is used only once you copy or link it into `fusion/`.

**A file in `fusion/` with the same name as a shipped template is
replaced.** At every start, Agency compares each file in `fusion/` named
like a shipped template, such as `fusion/metar.json`, with the template of
the version that is running. When they differ, Agency keeps the file as
`<name>.bak` (`fusion/metar.json.bak`) and puts the shipped template in its
place, with the file's permissions and owner. This happens whether or not
you changed the file. Only one earlier version is kept: the next
replacement of a file you changed overwrites the `.bak`. A file that still
holds exactly the template Agency put there earlier is replaced without
touching the `.bak`, so a later template update does not overwrite your
version kept there. Agency records what it wrote in `fusion/.written` (one
SHA-256 and name per line); without that file, or if it cannot be read,
every differing file is backed up. Fusion loads only `*.json` files, so a
`.bak` is never loaded. A link is never replaced, and a file with any other
name is never touched. When the file cannot be replaced (for example, the
folder is not writable), it is left as it is and the log says why.

To keep a template you changed, give your copy a name of its own, such as
`fusion/metar-local.json`, before you upgrade, and remove the file with the
template's name. When two files define the same service or command group,
Fusion reads the files in name order and the later file's definition
replaces the earlier one (the log warns, naming the file). `metar-local.json`
sorts before `metar.json`, so with both in the folder the shipped template
would win.

`clock.json` is Agency's own example; the others come from the MCPFusion
project, which publishes more definitions in its repository.

In **Needs**, names in capitals are values for `fusion/env`; those with
"optional" have a default.

| File | Service or group | Connects to | Type | Needs |
|---|---|---|---|---|
| `clock.json` | `clock` | the `/bin/date` program on the Agency machine; a small example command group | Commands | nothing |
| `elastic.json` | `elasticsearch` | an Elasticsearch cluster: list indices and search | REST API | `ELASTICSEARCH_URL`, `ELASTICSEARCH_USERNAME` and `ELASTICSEARCH_PASSWORD` |
| `google-search.json` | `google` | Google Programmable Search (the Custom Search JSON API) | REST API | `GOOGLE_SEARCH_APIKEY` and `GOOGLE_SEARCH_CX` |
| `google-workspace.json` | `google` | Gmail, Calendar, Drive and Contacts in Google Workspace, signed in per agent with `agency-auth` | REST API | `GOOGLE_CLIENT_ID` and `GOOGLE_CLIENT_SECRET` (from a Google Cloud OAuth client) |
| `httpbin.json` | `httpbin` | httpbin.org, a public service that echoes requests; a minimal example to start a definition from | REST API | nothing |
| `metar.json` | `metar` | aviation weather observations from aviationweather.gov | REST API | nothing |
| `microsoft365.json` | `microsoft365` | mail, calendar, contacts and files in Microsoft 365, signed in per agent with a code | REST API | `MS365_CLIENT_ID` and `MS365_TENANT_ID` (from your Microsoft Entra app registration) |
| `playwright.json` | `playwright`, `playwright_visible` | a web browser driven by the Playwright MCP server, without a window or on the desktop | MCP server (program) | Node.js (`npx`) and a web proxy at `127.0.0.1:8088`; optional `PLAYWRIGHT_USER_DATA_DIR`, `PLAYWRIGHT_VISIBLE_USER_DATA_DIR`, `XAUTHORITY` and `XDG_RUNTIME_DIR` |
| `trello.json` | `trello` | Trello boards, lists and cards | REST API | a Trello API key and token for each agent, entered with `agency-auth` |
| `unifyem.json` | `unifyem` | a UnifyEM endpoint management server | REST API | `UNIFYEM_URL`, and a UnifyEM administrator username and password for each agent, entered with `agency-auth` |

Before you use one, read it, and change your copy where it does not fit:

- **`google-search.json` and `google-workspace.json`** both define the
  service `google`; use one of them, or rename the service in your copy.
- **`playwright.json`** sends the browser's traffic through a proxy at
  `127.0.0.1:8088`; remove `--proxy-server` from your copy if you have
  none. Its default browser profile folders are named for another
  project: set `PLAYWRIGHT_USER_DATA_DIR` and
  `PLAYWRIGHT_VISIBLE_USER_DATA_DIR` in `fusion/env` to folders of your
  own.

Agency writes the folder again at every start, so it always matches the
version that is running: after an install, an `apt` upgrade, `agency
upgrade` or a replaced binary, the next start puts back a template you
changed there and removes one that is no longer shipped. Files you add to
the folder yourself are left alone. Make your changes in a copy in
`fusion/` under a name of its own, not in the template.

## Add a service

Services are defined by files, not in the WebUI.

1. Get a service definition: a JSON file with a `services` object. Start
   from a [shipped template](#shipped-templates). For other services, write
   your own; the MCPFusion project's configuration guide describes the
   format, and `httpbin.json` is a small one to start from.
2. Put the file in the `fusion/` folder of the data directory
   (`<AGENCY_HOME>/fusion/`, by default `~/.agency/fusion/`). Every `*.json`
   file there is loaded. For a shipped template, copy it under its own
   name, so that each start keeps it equal to the template (replacing it,
   and keeping the old file as `metar.json.bak`, when a new version ships
   a different one):

   ```
   cp ~/.agency/fusion-templates/metar.json ~/.agency/fusion/
   ```

   or, to make changes of your own, copy it under another name, which
   Agency never replaces:

   ```
   cp ~/.agency/fusion-templates/metar.json ~/.agency/fusion/metar-local.json
   ```

   or link it, so that it follows the template as Agency updates it:

   ```
   ln -s ../fusion-templates/metar.json ~/.agency/fusion/metar.json
   ```

   A linked template that a later version no longer ships stops loading;
   the log names the file. For the Debian package or a system install, run
   these as the `agency` account (`sudo -u agency …`) with `/opt/agency` in
   place of `~/.agency`.
3. Put the secrets the definition refers to (written as `${NAME}` in the
   file, such as a client ID or an API key) in `<AGENCY_HOME>/fusion/env`, one
   `NAME=value` per line. Keep that file readable by the service user only.
4. Restart Agency. Changes in the `fusion/` folder are read only at start.

The service's name is its key in the file's `services` object, such as
`microsoft365` or `metar`. Its tools are named after it:
`microsoft365_calendar_read_summary`, `metar_get`.

A file may also define command groups in a `commands` object. A command
group is listed under **Fusion services** and granted the same way as a
service. Its tools are named `<group>_<id>`, after the group's key in the
`commands` object and each command's `id`: the shipped group `clock` with a
command `date` gives the tool `clock_date`.

The [Check up](admin/checkup.md) report lists the `fusion/` and
`fusion-templates/` folders and the token store under Data. Its **Fusion
template updates** row lists the files in `fusion/` that this start
replaced, with their backups, those it could not update, and links named
like a template that point to a file that is not the shipped template. Its
**Fusion config warnings** row lists each rule in a file in `fusion/` that
Fusion does not apply or that does not fit its parameter, one per line with
the file, tool and parameter, for example a validation key such as `enum`
written beside `validation` instead of inside it, or a `default` outside the
parameter's range. The file still loads; the row is highlighted until the
file is corrected and Agency restarted. The same warnings are in the log at
start.

## Sending a command's output straight to the user

A command that prints a finished document, such as a weather report in
Markdown, can say so with a `document` block. The agent can then have the
output sent to the user as a chat message or as a file, instead of reading
it and typing it out again.

```json
{
  "id": "weather",
  "name": "Weather",
  "description": "Weather forecast for a location",
  "document": {
    "filename": "weather-{location}.md",
    "deliver": "file"
  },
  "parameters": [ ... ]
}
```

- `filename` (required) is the name of the file. `{location}` is replaced
  with the value of the command's `location` parameter; only letters,
  digits, `_` and `-` of the value are kept. It must be a file name, not a
  path.
- `mimeType` is optional; it is taken from the extension otherwise.
- `deliver` is optional and sets what happens when the agent does not say:
  `return`, `show` or `file`. Without it the default is `return`.

Such a tool has one more argument, `deliver`, which the agent sets for each
call:

| `deliver` | The user gets | The agent gets |
|---|---|---|
| `return` | nothing | the whole output, as for any other tool |
| `show` | the document's text as a chat message | a note that it was sent, and where the copy is |
| `file` | the document as a file, for example `weather-toronto.md` | a note that it was sent, and where the copy is |

You can ask for either in the chat ("send me the forecast as a file"); the
agent chooses the argument.

What to know:

- The document is the command's standard output only. The exit code and
  stderr are left out of it.
- With `show` and `file`, a copy is saved in the agent's workspace as
  `files/tool-output/<yyyymmdd>-<filename>`, for example
  `files/tool-output/20261216-weather-toronto.md`. A second run on the same
  day replaces that day's copy. An agent with a file-reading tool can read
  the copies later, for instance to compare several days.
- Copies are removed after 7 days. Set
  `agents.defaults.tool_output_retention_days` in `config.json` to keep
  them for another number of days, or to `-1` to keep them until you
  delete them. Only files whose name starts with a date are removed.
- When the document cannot be delivered, the agent gets the output instead
  and is told why, so it can still answer. This happens in a reply to
  another agent, in a turn with no chat (`agency agent`, a scheduled task
  with no chat, a service token), when the command prints nothing, and for
  `file` in a chat that can't receive files (the WebUI
  chat, devices and SecMsg) or when the file is larger than
  `agents.defaults.max_media_size`.
- `show` needs text output. Anything else is refused as a message; use
  `file`.
- A command that fails delivers nothing: the call fails and the agent gets
  the error, with the command's output (see
  [What the agent sees](#what-the-agent-sees)).
- The agent needs no extra tool grant: it can only send the command's own
  output to the chat it is already answering.

## How a service signs in

The definition says how Agency authenticates to the service:

| Type in the file | Who signs in | How |
|---|---|---|
| `bearer`, `api_key`, `basic` | Nobody | Agency uses the key or password from `fusion/env`. The same credential serves every agent. |
| `oauth2_device` | Each agent's user | A code shown in the chat, entered on the provider's sign-in page. |
| `oauth2_external` | Each agent's user | The `agency-auth` helper on a computer with a web browser. Used for Google. |
| `user_credentials` | Each agent's user | The `agency-auth` helper asks for the values (such as a personal API key). |

Sign-ins belong to the **agent**: Alice's Microsoft 365 sign-in is used only
by Alice. To reach two accounts, use two agents.

## Give an agent access

An agent needs two things, both on the **Agents** page (see
[Tools and skills](agents/tools-and-skills.md#grant-tools)):

1. On the agent's card, turn on **Fusion (REST-API tools)** ("Lets this agent
   use the Fusion services ticked under Tools.").
2. In the card's **Tools** section, under **Fusion services**, tick each
   service the agent may use.

Changes are saved automatically. The switch alone grants nothing: an agent
with Fusion on and no service ticked has no Fusion tools, and Check up marks
it ("Fusion on with no service").

In `config.json` the same grant is the `fusion` switch plus the service
names in the agent's `mcp_tools` list (shared with
[external MCP servers](mcp.md#external-mcp-servers)):

```json
{
  "id": "alice",
  "fusion": true,
  "mcp_tools": ["metar", "microsoft365_calendar"]
}
```

An entry admits every tool whose name starts with it, so
`microsoft365_calendar` grants only the calendar tools of the
`microsoft365` service. To take away single tools, such as
`microsoft365_calendar_event_delete`, list them under **Denied tools**.

## Signing in

The agent handles sign-in in the chat. You act on what it relays.

### With a code (device sign-in)

1. Ask the agent to use the service ("what is on my calendar today?").
2. The first time, the agent relays a message like:

   ```
   You need to authenticate to continue. Please:
   1. Visit: https://microsoft.com/devicelogin
   2. Enter code: ABCD-EFGH
   ```

3. Open the address, enter the code and sign in with the account the agent
   should use.
4. Ask the agent to try again.

### With the agency-auth helper

1. Ask the agent to use the service. When it is not signed in, it gives you a
   command such as:

   ```
   agency-auth eyJ1IjoiaHR0cHM6Ly9jbGF3LmV4YW1wbGU...
   ```

2. Within 15 minutes, run that command on a computer with a web browser,
   and sign in when the browser opens (or type the values it asks for).
3. Ask the agent to try again.

The computer running `agency-auth` must reach Agency's web address: the
**Hostname / external URL** on the **Network** page when set, otherwise the
HTTPS address Agency derives (for example `https://<host name>:18443`). A
computer other than the Agency machine must also be in **Allowed networks**
on the same page (see [Network access](admin/network.md)). The sign-in itself does not need the WebUI login.

`agency-auth` is included in every release download, next to `agency`. If you
build Agency from source, `make build` builds it too (or `make agency-auth` on
its own); the binary is written to `build/agency-auth`.

To sign in again to a service that uses `agency-auth`, for example with a
different account, ask the agent to run the service's sign-in setup again.
That discards the old sign-in and gives you a new command.

## Tokens

- Sign-in tokens are kept in `<AGENCY_HOME>/internal/fusion-tokens.db`, one
  set per agent and service, and refreshed automatically.
- The nightly [backup](admin/backup.md) includes them.
- If the token store cannot be opened, every Fusion tool is disabled and
  the **Fusion token store unavailable** [alert](admin/alerts.md) is raised; restart Agency once
  the file is readable.
- Sign-ins are kept under the agent's ID. An agent whose ID changes must
  sign in again.

## What the agent sees

- One tool per endpoint, named `<service>_<endpoint>`, with the descriptions
  from the definition.
- For a service that uses `agency-auth`, a `<service>_auth_setup` tool that
  produces the `agency-auth` command.
- Tools that delete data or cannot be undone (all `DELETE` endpoints, and
  any the definition marks as destructive) are listed but refuse to run
  unless `fusion/env` contains `MCP_FUSION_ALLOW_DESTRUCTIVE=true`. The
  agent can tell you the capability exists.
- Each call is checked against the definition before anything is sent or
  run: a parameter marked `"required": true` must be given, and a value
  must fit the parameter's `validation` rules (`enum`, `pattern`,
  `minLength`, `maxLength`, `minimum`, `maximum` and `format`, such as
  `date` or `email`). A call that breaks one fails with a message naming the
  parameter, for example `validation failed for parameter $top: must be at
  most 1000 (value: 2000)`.
- One tool per command of a command group, named `<group>_<id>`. A command
  that exits with a code other than 0, is killed, or cannot be started fails
  the call. The agent still gets what happened (such as `command exited with
  code 3`), the exit code, and the command's standard output and standard
  error. A command whose non-zero exit code is a normal answer (such as
  `grep`'s 1 for "no match") can list it as a success in a static control
  parameter `success_exit_codes`, for example
  `{"name": "success_exit_codes", "type": "array", "location": "control",
  "static": true, "default": [1]}`. A command that runs past its `timeout`
  is stopped, with anything it started, and fails the call the same way.
- Output from a service or a command reaches the agent marked as untrusted
  content, also when the call fails.
- A clone or [sub-agent](agents/subagents.md) of Alice uses Alice's sign-ins.
- Agents on a CLI provider reach the same tools through Agency's MCP host
  (see [Agency as an MCP server](mcp.md)).

When progressive tool discovery is on (the **MCP** → **Config** page),
Fusion tools are hidden from the model until it searches for them.
