# Modules

A module is a major feature built into Agency that you turn on or off for the whole install. Today there are two: **Maestro** and **Forum**.

A module that is off is off for every agent: none of them has its tools, whatever the agent's own switch says.

## Turn a module on or off

1. In the sidebar, open **Services** and click **Modules**.
2. Each module is one row: its name, whether it is **On** or **Off**, and what it does.
3. Click the switch. The change is saved and applied at once; no restart is needed.

Turning a module on again gives each agent back what it had. The agents' own switches are not changed by the module switch.

| Module | Default | Agent's own switch | With the module off |
|---|---|---|---|
| **Maestro** | On | **Maestro** on the agent's card (`maestro.enabled`) | No agent has the Maestro tools or can use its `maestro/` folder through the file tools. Projects and tasks on disk are kept. |
| **Forum** | On | **Allow forum** on the agent's card (`forum`) | No agent has the forum tools. A forum that is already running finishes. Forum files are kept. |

An agent has a module's tools only when both switches are on: the module's and its own.

## In `config.json`

The switches are the `modules` block:

```json
{
  "modules": {
    "maestro": true,
    "forum": false
  }
}
```

- A module the block does not name is at its default. With no block at all, every module is at its default.
- Agency writes the block the first time you change a switch on the **Modules** page.
- A key that is not a module is reported at start as an unknown config key and ignored.

## Where it shows

- [Check up](./checkup.md) has a row for each module, **Module: Maestro** and **Module: Forum**, saying **On.** or **Off for the whole install (Modules page).** When a module is off, the row names the agents whose own switch is still on.
- In the full report, such an agent's switch reads **on (module off)**.
- The change is in the [audit log](./audit.md) as a configuration save of `modules`.

## From the API

- `GET /api/modules` lists every module with `id`, `name`, `description`, `enabled` and `default`.
- `PUT /api/modules/<id>` with `{"enabled": true}` or `{"enabled": false}` sets one switch and answers with the same list.
