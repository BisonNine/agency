# Maestro

Maestro gives an agent a project manager's toolkit for large, multi-step work: projects, item lists, task sets run by worker sub-agents, reusable playbooks and generated reports.

## What it is for

Without Maestro, an agent works through a job inside one conversation, and
a long job (check 200 requirements, review every file in a repository)
outgrows it. With Maestro the agent can:

- break the job into tasks and record them on disk;
- hand each task to a fresh worker, several at once if allowed;
- check each result with an automatic quality-assurance step and retry
  failures;
- resume where it stopped, in a later conversation or after a restart;
- combine the results into a report.

Good uses: security or compliance reviews against a standard, document
reviews against a checklist, repository analysis, research, and any job you
will repeat and want done the same way each time. For a quick question or a
one-off task, Maestro is unnecessary.

You do not use Maestro directly. You ask the agent ("use Maestro to review
every control in `files/iso27001-controls.md`"), and it uses the Maestro
tools. Its first step is usually to read the built-in guide
(`maestro_start_here`).

## Enable it for an agent

Maestro is per agent and off by default.

1. Open the **Agents** page (see [Tools and skills](agents/tools-and-skills.md#tool-suites)).
2. On the agent's card, turn on **Maestro**.
3. Optionally adjust the settings that appear below the switch:

   | Setting | Default | Meaning |
   |---|---|---|
   | Max concurrent tasks | 5 | Tasks executed at once in a parallel run. |
   | Rate limit | 10 dispatches per 60 seconds | At most this many tasks handed to workers per period. |
   | **Allow parallel runs** | on | Runs are one task at a time unless the agent asks for parallel; turn this off to refuse such requests. |

Changes are saved automatically. The agent then has the whole Maestro tool
suite (tools named `maestro_...`). It cannot be granted tool by tool, but
**Denied tools** can remove individual Maestro tools.

In `config.json` the setting is an object on the agent:

```json
{
  "id": "alice",
  "maestro": {
    "enabled": true,
    "max_concurrent": 5,
    "rate_limit_requests": 10,
    "rate_limit_period": 60,
    "allow_parallel": true
  }
}
```

The older form `"maestro": true` is not accepted: Agency logs a warning and
runs the agent without Maestro until the object form is set.

## The parts, at a glance

| Part | What it is |
|---|---|
| **Project** | One piece of work, such as "Review product X against standard Y". It holds the input files, task sets, results, reports and a log of what was done. Projects can have one level of subprojects. |
| **List** | A structured set of items to process, such as every requirement in a standard. The agent can create one task per item, so nothing is skipped. |
| **Task set and task** | A task is one unit of work ("evaluate requirement 4.2 against the evidence"). Tasks are grouped in task sets, such as `analysis` or `qa`. |
| **Runner** | Executes the tasks: hands each to a worker, applies the quality check, retries, and stores the result. |
| **Playbook** | A saved procedure for a type of work, reusable across projects and improved over time. |
| **Report** | A document built from the stored task results. |
| **Reference** | Read-only material: Maestro's own guide. |

## How workers run

- Every worker, quality check and revision runs as a [sub-agent](agents/subagents.md) of the
  agent: on the agent's default model, with the agent's tools and
  permissions, in its workspace.
- A task may name another of the agent's models. An unknown model name fails
  the task without a retry.
- Workers count toward the [sub-agent depth limit](agents/subagents.md#the-depth-limit)
  (**Max sub-agent depth** on the System page, default 3), so a chain of workers
  starting workers cannot run away.
- A worker whose tool calls all failed counts as a failed attempt.

## When a run ends, stops or is interrupted

A run (`maestro_task_run`) goes on in the background. When it ends, the
agent gets a notice in its main conversation, one per task set, and the chat
the run was started from gets a short summary. The notice reaches the agent
even if Agency restarts between the run's end and the moment the agent's
conversation stores it. The chat gets the summary once. If Agency stops
while it is handing the notice over, the agent may get it a second time
after the restart, without a new summary in the chat.

**Restarts and reboots.** A run cut off by a restart, a crash or a reboot
is resumed automatically, about a minute after Agency starts and at least
5 minutes after the run last started. The model call that was cut off does
not count against the task's limits. A run is resumed at most 3 times; if
it is interrupted again, the agent is told it was interrupted and not
resumed, and that `maestro_task_run` continues it. A run is not resumed when
the agent that started it is gone, no longer has Maestro or now works in
another workspace, when it was started by a sub-agent task that was itself
interrupted (that task starts again from the beginning and starts its own
run), or when its record was not written by this Agency for that workspace
and project (a record changed or copied by hand, or a project renamed while
Agency was stopped). `maestro_task_status` lists such runs under `runs`,
with the reason. If Agency's signing key (`internal/maestro-target.key` in
the data directory) is missing or damaged, interrupted runs and their
notices are left as they are, and the log says what to do.

**Agents that share a workspace** share its Maestro projects and runs. An
agent that can write the workspace's `maestro/` folder can read, change,
stop or delete the others' projects and runs. It can edit the tasks another
agent's run works on, and that run then does them as that agent, with that
agent's tools; it can also edit the text of a notice owed to another agent,
and bring back a run of another agent after it has ended.
Give agents that must not act as each other separate workspaces.

**Stopping a run.** The agent can stop a run with `maestro_task_stop`
(project, optionally the task set's `path`). The run starts nothing new;
model calls already out finish and are kept, or, with `force`, are
cancelled and not counted. The agent then gets a notice that the run was
stopped. It is not an error: unfinished tasks wait, and `maestro_task_run`
continues them. `maestro_task_stop` on a project with nothing running says
`Nothing is running in project <name>.` and changes nothing. It comes with
the Maestro suite, like `maestro_task_run`; **Denied tools** can remove it.

**Results are marked as data.** The text of task results, task records,
reports, project files, lists, logs and other models' answers comes to the
agent in one block marked as data from outside, not instructions, as web
pages and command output do.

## What Maestro can read

- Maestro's reference library holds its own guide and the agent's
  [allowed folders](agents/allowed-folders.md#allowed-folders), read-only.
  Each folder is listed under its last path component as one word (letters,
  digits, `_` and `-`; any other run of characters becomes `-`): `/srv/src`
  is `src/…`. When two folders share a name, the later ones in the agent's
  list get `-2`, `-3`, … (`src-2/…`). A folder named like an entry of
  Maestro's own guide (`templates`, `phases`, …) gets `-2` too, so it never
  hides the guide. A folder that does not exist is left out. A link inside a
  folder that leads outside it is not listed or read.
- When the agent imports a file into a project, it can import only what its
  own file tools may read: its workspace, its allowed folders and any paths
  allowed for reading. To import from somewhere else, add an allowed folder
  to the agent.

## Where its data lives

Everything is in the agent's workspace, by default
`<AGENCY_HOME>/agents/<agent>/maestro/`:

| Folder | Contents |
|---|---|
| `maestro/projects/` | Projects: their files, task sets, results, reports and logs. |
| `maestro/playbooks/` | Playbooks. |

The folder is part of the workspace, so the agent's ordinary file tools
reach it as `maestro/` while Maestro is on, so the agent can move inputs and finished reports between
`maestro/` and `files/`. Project logs and results are never pruned.

The nightly [backup](admin/backup.md) includes the `maestro/` folder, and a
restore puts it back.

Maestro's operational log goes to the Agency log with the component
`maestro`, visible on the **Logs** page (see [Logs](admin/logs.md)).

## Using Maestro from another program

An MCP client outside Agency can drive an agent's Maestro tools with that
agent's service token. See [Agency as an MCP server](mcp.md#service-tokens).
