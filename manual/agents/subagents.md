# Sub-agents

A sub-agent is a short-lived copy of an agent that works on one task and reports back, so the main conversation stays uncluttered.

## What a sub-agent is

When Alice spawns a sub-agent, Agency makes a temporary **clone** of Alice. The clone has:

- Alice's folder, instruction files, tools and skills, including shell commands if Alice has them;
- Alice's **sub-agent models**, or her own models when none are set (see [Sub-agent models](#sub-agent-models));
- a fresh conversation that starts with the task, without Alice's chat history;
- a copy of Alice's long-term memory. What it writes to memory stays in the copy and is thrown away; Alice's memory is never changed by it.

Nothing the clone says appears in Alice's conversation. Only its result comes back. The clone is deleted once its result is delivered.

Sub-agents are useful for self-contained work (research, a long file review) or to run a heavier model on one demanding step while the agent itself stays on a lighter one.

## Allow an agent to spawn

1. Tick `agent_spawn` under **Internal tools** on the agent's card. Tick `agent_status` and `agent_list` too if the agent should check on its background tasks. `agent_cancel` and `agent_models` come with `agent_spawn` (they are not boxes of their own); add either to the agent's **Denied tools** (`deny_tools`) to withhold it.
2. To let Alice spawn a copy of **another** agent, tick that agent under **Agent interaction** on her card (`subagents.allow_agents`; see [Messages between agents](./messaging.md#who-may-message-whom)). An agent may always spawn copies of itself once it has the tool.

## How the agent uses it

With the `kind` argument, `agent_spawn` calls a task model instead of a sub-agent: see [Task models](../providers/task-models.md#agents-using-task-models).

The `agent_spawn` tool takes:

| Argument | Meaning |
|---|---|
| `task` | The instructions for the sub-agent (required). |
| `mode` | `callback` (default): run in the background and notify the agent when done. `wait`: run to the end before the call returns. Either way the agent gets a notice naming the result file, `tasks/<uuid>-results.json`, and reads the sub-agent's output there; it is never returned inline. |
| `name` | A short label for the task; required in `callback` mode. |
| `agent_id` | Another agent to copy instead of itself; needs `allow_agents`. |
| `model` | One of the copied agent's sub-agent models to run instead of the first one, by its name or its [id](../providers/concepts.md#model-ids), never by the provider's API model string (the model entry's `model`). A model it can't use is refused, listing the id and name of each one it can. `agent_models` lists them beforehand (see below). |
| `character_card` | A [character card](./character-cards.md) the sub-agent runs as, instead of the copied agent's own. The card must exist. |
| `billing` | The [billing code](../admin/billing.md) for the sub-agent's work and everything it starts, instead of the agent's own: 1 to 64 letters, digits, `-`, `_` or `.`. |

`agent_models` lists the models the agent may give `agent_spawn` as `model`, by the same rules `agent_spawn` applies: for each, its `id`, `name`, `provider` and `uses`, which are `agent` (a sub-agent of itself; the first is the default) and the task-model kinds it may use the model for (`text`, `image`, `tts`, `stt`). The optional `kind` argument (`agent` or a task-model kind) lists one use only. A sub-agent of another agent (`agent_id`) runs on that agent's models, which it does not list. For example:

```json
{"models":[{"id":"3fa9c1","name":"Flash","provider":"openrouter","uses":["agent","text"]},
           {"id":"7b20e4","name":"Writer","provider":"anthropic","uses":["text"]}]}
```

In `callback` mode the result is written to the agent's `tasks/` folder and the agent is told where; `agent_status` and `agent_list` show progress. A task's status is `running`, `done`, `error` or `cancelled`.

A `callback` task interrupted by a restart, a crash or a reboot is started again from the beginning, at most three times; after that it ends with the error "gave up after 3 interrupted restarts", and the agent is told, as for any finished task. A task started by one of the agent's own `callback` sub-agents (not one with `agent_id`) that was itself interrupted is not started again, since that sub-agent starts its own tasks again: it ends with an error saying so. A result that had not yet reached the agent when Agency stopped is delivered to the agent after the restart; the chat is not sent the task notification again. [Maestro](../maestro.md#when-a-run-ends-stops-or-is-interrupted) runs are resumed after a restart under the same limits.

A sub-agent's model calls are billed to the agent's current [billing code](../admin/billing.md), or to the one `billing` names. The sub-agent may change its own code with its `billing` tool; the agent's code stays as it is, and a task restarted after a restart keeps the code it had.

## Stopping sub-agents

- `/cancel` stops only the reply the agent is working on. Its sub-agents keep running, including one the reply was waiting on in `wait` mode: that one finishes and its result reaches the agent later, as a background result, like a `callback` task's. The reply to `/cancel` says how many background tasks are still running.
- `/cancel all` also stops every running task of the agent, and the tasks they started.
- The agent cancels its own tasks with `agent_cancel`: `{"uuid": "<task id>"}` for one, `{"all": true}` for all. The tasks each one started are cancelled with it. It answers how many were cancelled and which had already finished; another agent's task is unknown to it, as with `agent_status`.

A cancelled task's status is `cancelled` and it sends no result. What it had written so far stays in its results file, marked incomplete. It is not started again after a restart. [Task model](../providers/task-models.md) calls made with `agent_spawn` are tasks too and stop the same way. Shell jobs are not sub-agents: `agent_cancel` never stops them; `/cancel all` does (see [Shell commands and jobs](./shell.md)). [Maestro](../maestro.md) runs are left alone by both commands.

[Maestro](../maestro.md) tasks also run as sub-agents of the agent that dispatches them.

## Giving a sub-agent files

A sub-agent starts with only the task it is given. When the task needs the content of files, Alice does not have to read them and copy the text into the task: `agent_spawn` takes `files`, a list of up to 10 paths in her folder, such as `files/brief.md`, and Agency adds each file's content to the task under its path. Several sub-agents given the same list start with the same text.

- The files must be text files inside Alice's `files/` folder. A link that leads out of `files/` is refused.
- They are read with Alice's permission, so Alice needs a file-reading tool. A sub-agent of another agent (`agent_id`) receives the content even though it cannot open Alice's files itself.
- Each file may hold 256 KB, and all of them together 1 MB.
- A file that is missing, is not text, is too large or is outside `files/` refuses the spawn, and Alice is told which file.
- The files are read when the sub-agent starts. A background task that is relaunched after a restart reads them again as they are then, and fails if one can no longer be used.
- A file under `files/tool-output/` is passed to the sub-agent as untrusted content, as the file tools pass it.

With `kind`, `files` are a task model's inputs instead (see [Task models](../providers/task-models.md#agents-using-task-models)). Maestro tasks and messages to other agents do not take files.

## Sub-agent models

**Sub-Agent models (tried in order)** on the agent's card (`subagents.models`) is the model chain its sub-agents run on. A sub-agent starts on the first worker model and falls back along the list; a `model` given to `agent_spawn` must be one of them, and a sub-agent of another agent (`agent_id`) uses that agent's worker models. Maestro tasks follow the same rule.

Leave the list empty and sub-agents use the agent's own **Models** list, as the card says.

Set sub-agent models when the agent itself should answer on one kind of model and delegate on another. A manager on a fast API model, for example, can hand its work to command-line models that run in the source tree with the development tools, which an API model confined to the agent's folder cannot reach. A spawn is refused, and the agent told, when the sub-agent model list names no enabled model.

## The depth limit

A sub-agent can spawn sub-agents of its own, up to a limit, so a runaway chain cannot happen.

- A normal turn runs at depth 0, the sub-agents it spawns at depth 1, theirs at depth 2, and so on.
- A spawn is refused once the spawning agent is already at the limit: "maximum sub-agent depth (3) reached; …".
- `agent_spawn`, Maestro dispatch and asks to other agents (see [Messages between agents](./messaging.md)) all count against the same limit.
- Scheduled jobs start at depth 0.

Set the limit on the **System** page, in **Agent**, as **Max sub-agent depth** (blank or 0 means the default, 3). It applies to agents on command-line models too.

## Isolating untrusted content

A default self-spawn (`agent_spawn` without `agent_id` or `kind`) clones the calling agent so the worker has the tools and files a real subtask needs. Because it inherits those tools, a self-spawn is for context management, not privilege reduction.

When an agent with sensitive tools (such as `shell_exec` or `msg_send`) needs to summarise or analyse untrusted external text (an email body, a scraped page, an attachment), you have two ways to run that step without giving the model those tools:

- **Call a task model (`kind: "text"`):** runs a single toolless model call and returns the text, on the Generate text models or on one of the agent's own models named with `model` (see [Task models](../providers/task-models.md#agents-using-task-models)).
- **Delegate to a restricted agent (`agent_id`):** create a dedicated agent (for example Bob) with only the read-only tools the task needs, allow Alice to reach Bob under **Agent interaction** (`subagents.allow_agents`), and pass `"agent_id": "bob"` to `agent_spawn` (or message Bob with `agent_message`). The sub-agent then runs with Bob's tools, models and folder scope rather than Alice's.

## Temporary agents

Sub-agents are one kind of **temporary agent**: an agent created while Agency runs, not listed in the configuration. [Forums](../forums/index.md#who-can-take-part) create temporary agents too. In plain terms:

- **Clones** copy a configured agent, as described above.
- **Fresh** temporary agents start empty: their own empty folder, no instruction files, no skills and no tools.

Temporary agents never appear on the Agents page, on **Check up** or in a device's agent list, and no chat routes to them. Their conversation and memory copy are kept in `internal/temp/` in the data directory, which backups leave out. A sub-agent left behind by a crash is removed at the next start, and a temporary agent idle for 24 hours is deleted. In the logs a clone is named after its agent, for example `alice (clone 1a2b3c4d)`; [audit](../admin/audit.md) records list it under `alice`.

A [human agent](./human-agents.md) is never cloned or spawned.
