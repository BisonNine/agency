# Check up and the full report

The **Check up** page lists the settings that most often need attention, and its **Full report** button downloads a PDF of everything the install can do.

Both are built from the configuration Agency has loaded. Neither ever shows a password, key or token: credentials appear only as set or not set.

## Read the Check up page

1. Click **Check up** in the sidebar.
2. The first line names the product, version, build and platform. Quote it when asking for help.
3. The table has three columns: **Action**, **Item**, **Status**.
4. A row with a warning icon in **Action** (and a highlighted background) is one where action is recommended. Rows without it are for your information.

Fix the marked rows first. Then re-open **Check up**; it is rebuilt each time the page loads.

## Rows and what to do

### Listeners

One row each for **WebUI/API HTTP**, **WebUI/API HTTPS**, **Device HTTP**, **Device HTTPS** and **MCP host (local tools)**. The status says "Enabled for localhost", "Enabled for network access" or "Disabled.", which certificate is used, and which networks are allowed.

| Marked when | What to do |
|---|---|
| **WebUI/API HTTP** is "Enabled for network access (unencrypted)" | On the **Network** page set **HTTP** → **Scope** to **Localhost only** and use HTTPS from other machines. See [HTTPS and certificates](./https.md). |
| **WebUI/API HTTPS** is "Disabled, while HTTP is enabled for network access." | Turn HTTPS on (**Listen on** → **All interfaces**), and HTTP back to localhost. |
| **Device HTTP** is "Enabled for network access (unencrypted)" | Set the device listener's **Protocol** to **wss (HTTPS)**. See [Network access](./network.md#the-device-listener). |

A self-signed certificate is stated, never marked.

Behind a proxy, plain HTTP on these listeners is not marked, because the proxy does the encryption. A **Proxy** row names it: each **Trusted proxies** entry, and each https or wss external address that Agency's own HTTPS does not serve.

### Other rows

| Item | Marked when | What to do |
|---|---|---|
| **Reverse proxy** | Requests seem to arrive through a proxy on this machine that is not in **Trusted proxies**, so the allowed networks and the lockout don't apply. It shows once a request from localhost carried forwarding headers since Agency started. | Click the item to open **Trusted proxies** on the **Network** page and add the proxy's address, usually `127.0.0.1`. See [Remote access](./remote-access.md#what-to-set-in-agency). |
| **Encrypted Matrix rooms** | The Matrix channel has seen encrypted rooms since Agency started; it can't read them. | Use a room with encryption off. Click the item to open [Matrix encryption](../channels/matrix.md#encryption). |
| **TLS certificate expiry** | Your own certificate expires within 14 days, or has expired. | Renew the certificate files. See [HTTPS and certificates](./https.md#renewals). |
| **Data directory permissions** | Folders or files under the data directory are more open than their configured modes (`security.permissions`). Unmarked, it lists every area's modes. | Restart Agency, which sets them, or `chmod` each to the mode the row names. See [File permissions](./logs.md#file-permissions). |
| **Access for other users** | A mode in `security.permissions` gives other users of the machine access. The row names each setting and its mode. | Set the last digit of each named mode to `0`, unless you mean it. See [File permissions](./logs.md#file-permissions). |
| **Home directory** | The home directory Agency runs with is its data directory or inside it, so CLI providers may not run. | Click the item and follow [Home directory in the data directory](../getting-started/install.md#home-directory-in-the-data-directory). |
| **WebUI chat token** | The WebUI channel is on without a token. | Set a token for the WebUI channel (`channels.webui.token`). It is for non-browser clients only. |
| **Device auto-approve** | New devices are paired without approval. | Turn off **Auto-approve pairings** on the **Network** page. See [Devices](../channels/devices.md). |
| **Device voice replies** | Shown while the device listener is enabled: "Off" when **Text to speech** on the **Task models** page has no model, else the models tried in order, the length limit, and any agent with **Voice replies to devices** switched off. Marked "No usable model" when no model in that list can speak (the row names each and why, for example "no voice is set, and this provider needs one"). | Click the item to open the **Task models** page. Add a speech model to **Text to speech**, enable the listed ones and their providers, or give a model the **Voice** its provider needs. See [Voice replies](../channels/devices.md#voice-replies). |
| **File confinement** | Agents may read (or read and write) outside their workspace. | On the **System** page, under **Agent**, turn on **Restrict to workspace**, unless you mean it. See [Files and allowed folders](../agents/allowed-folders.md#install-wide-file-settings). |
| **Shared knowledge base** (agent) | A shared knowledge base of an agent with **Allow knowledge bases** on is not used: its folder does not exist. | Create the folder, or fix or remove the row on the **Agents** page. See [Knowledge bases](../agents/knowledge-bases.md#own-and-shared-knowledge-bases). |
| **Allowed folder** (agent) | A saved allowed folder is ignored: its path is not absolute, or the folder does not exist. | On the **Agents** page, fix the path or remove the folder, or create the folder. See [Allowed folders](../agents/allowed-folders.md#allowed-folders). |
| **Ignored models** | The config file has model entries Agency does not use. The row names each (its name, model and provider) and why: another entry has the same name and only one is used (the row says which), its provider does not exist or is invalid, its `id` is malformed or the same as an earlier entry's, or the entry itself is invalid (for example, it has no name). These entries still appear on the **Models** page. | Click the item to open the **Models** page, then rename, fix, or delete each entry; for an `id` problem, delete the entry's `id` line in `config.json`. See [Model names are unique](../providers/concepts.md#model-names-are-unique) and [Model ids](../providers/concepts.md#model-ids). |
| **Models** (agent) | None of the agent's models is in the model list and enabled, so its turns fail with "no model configured". It does not run on the default model instead. | On the **Agents** page, give it an enabled model, or enable its model on the **Models** page. An agent with no models of its own uses **Default models** on the **System** page. |
| **Memory models**, **Memory models** (agent) | A memory model is not in the model list or is disabled, so it is skipped. The agent's own first model is used. | Add the model on the **Models** page, or remove it from the list on the **System** or **Agents** page. |
| **Shell access** | Some agent may run shell commands and the deny patterns are off. | Check that each listed agent should have `shell_exec` ticked. See [Tools and skills](../agents/tools-and-skills.md#shell-commands). |
| **Tool server (CLI)** | One row per CLI that an enabled model runs on. Marked when the CLI is not registered, is registered to a different address (named in the row), is not installed, or the tool server is off. "Not checked." when Agency could not read the CLI's settings. | Click the row: it opens the CLI's row on the **Providers** page, where **Register tool server** (or **Replace**) fixes it, or **MCP** → **Config** while the tool server is off. See [CLI providers](../providers/cli-providers.md#tools-agency-s-mcp-server). |
| **Fusion on with no service (agent)** | Fusion is on for an agent but no service is ticked, so it has no Fusion tools. | Tick its services under **Fusion services** on the **Agents** page. See [MCPFusion](../mcpfusion.md#give-an-agent-access). |
| **Person's chat (name)** | A person's chat is on a channel that is not set up. | Set up that channel, or bind the person to a channel that is. See [Human agents](../agents/human-agents.md). |
| **Channels accepting any sender** | A messaging channel allows anyone (`*`) to message it. | Limit its allowed senders (**Allow From**) on that channel's page. See [Channels](../channels/index.md). |
| **Allowed senders listed by name** | An **Allow From** entry is a username (`@name`) or carries one (`id\|name`). A username lets nobody in: senders are matched by ID. | Replace the entry with the sender's ID on that channel's page. The log line of a refused sender shows their ID. See [Channels](../channels/index.md). |
| **Message content in logs** | Message text or full prompts are written to the logs. | Turn off the logging options named in the row unless you need them. See [Logs](./logs.md#logging-options). |
| **Audit log** | The audit log file is missing. | Restart Agency; it creates the file at start. See [Audit log](./audit.md). |

These rows are information or a recommendation; none is marked:

- **Proxy**: the proxies Agency is reached through (see [Listeners](#listeners)).
- **Install-wide shell setting**: an old install-wide shell setting is in the config and has no effect. Shell commands are allowed per agent.
- **File confinement vs shell (agent)**: the agent's file tools are confined, but it can run shell commands, which are not.
- **Allow CLI to bypass restrictions (provider)** and **CLI bypass not allowed (provider)**: whether each CLI provider may skip its own permission prompts. See [CLI providers](../providers/cli-providers.md#allow-cli-to-bypass-restrictions).
- **Shell access with outside input (agent)**: the agent can run commands (`shell_exec`, or a CLI provider with permission checks bypassed (**Allow CLI to bypass restrictions**)) and appears to accept input from sources other than you: message API tokens, an open `*` channel, `web_fetch`, `web_search`, MCP or Fusion tools, classifiers, or a watched allowed folder. It is a recommendation, not a warning: consider the risks and whether the agent needs this level of access. Click the item to open **Agents**. To keep outside content away from an agent that runs commands, see [Sub-agents](../agents/subagents.md#isolating-untrusted-content).
- **No tools (agent)**: the agent has no tools. See [Tools and skills](../agents/tools-and-skills.md).
- **Speech to text** and **Vision**: "No model in Transcription." or "No model in Describe images." while that list is empty on the [Task models](../providers/task-models.md) page (marked "No usable model: …", naming each model and why, when the list has models but none can be used), so voice messages are not transcribed, or images are not described for models that can't see them. The row links to the page.
- **Classifier model (agent)** and **Classifier (agent: id)**: the agent's classifier model is not set or not in the Classification list on the [Task models](../providers/task-models.md) page (the row says so when that list is empty), or a classifier definition is invalid and not run. See [Classifiers](../agents/classifiers.md#check-up).
- **MCP servers running local programs**: [MCP servers](../mcp.md#external-mcp-servers) started as programs on this machine.
- **Sub-agent spawning**: how deep [sub-agents](../agents/subagents.md) may nest.

## Download the full report

1. On the **Check up** page, click **Full report**.
2. The PDF opens in a new tab. Save or print it from there.

The PDF has these sections, in order:

| Section | What it holds |
|---|---|
| Identity | Product, version, build, host. |
| Security assessment | The same table as the Check up page. A `*` in the first column means action is recommended. |
| Summary | The user Agency runs as, and what it can reach: files, shell, outbound and inbound network, messaging, devices, external programs, skills. |
| Network | Every listener, where it listens, and its allowed networks. |
| Providers and models | API and CLI providers, enabled models, and which model does what. |
| Credentials and tokens | Each credential as set or not set. |
| Channels | Enabled channels, who may message them, and which agents answer. |
| Agents | Per agent: its settings (models, memory, sub-agents, suites, **Forum**, **Character card** with a missing or ignored card marked, **Character card tools**, **Allow classifiers**, **Classifier model** with an unusable model marked, **Shell jobs (shell_ctrl)** with the job limits, and **Shell access with outside input**: the sources other than you it accepts input from, and how it can run commands), tools (with `forum_launch` listed when **Allow forum** is on and `shell_ctrl` "with shell_exec"), folder access, MCP access, and its [classifiers](../agents/classifiers.md#check-up) with invalid ones marked. |
| External services | MCP servers and skills. |
| Devices | Paired devices and pending pairings. |
| Data | Where the config, logs, conversations, memory, character cards, classifiers, shell job logs and other data are stored, and the Fusion configs replaced at start and the warnings Fusion gave while loading them (**Fusion config warnings**, highlighted when there is one; see [MCPFusion](../mcpfusion.md#add-a-service)). |
| Scheduled activity | Scheduled jobs, task orchestration, and background tasks. |

A part that cannot be read shows as "unavailable" with the reason; the rest of the report is still produced.
