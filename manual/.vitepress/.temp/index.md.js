import { ssrRenderAttrs } from "vue/server-renderer";
import { useSSRContext } from "vue";
import { _ as _export_sfc } from "./plugin-vue_export-helper.1tPrXgE0.js";
const __pageData = JSON.parse('{"title":"Agency Manual","description":"","frontmatter":{},"headers":[],"relativePath":"index.md","filePath":"index.md"}');
const _sfc_main = { name: "index.md" };
function _sfc_ssrRender(_ctx, _push, _parent, _attrs, $props, $setup, $data, $options) {
  _push(`<div${ssrRenderAttrs(_attrs)}><h1 id="agency-manual" tabindex="-1">Agency Manual <a class="header-anchor" href="#agency-manual" aria-label="Permalink to &quot;Agency Manual&quot;">​</a></h1><p>Agency is a self-hosted program that runs one or more personal AI assistants on a computer you control. Each assistant, called an agent, has its own models, tools, files and memory, and you reach it through the WebUI chat, chat apps such as Telegram, Slack and Discord, or paired devices. This manual covers installing Agency, connecting it to models, setting up agents and channels, and running it safely.</p><p>New to Agency? Start with the <a href="./getting-started/overview.html">Overview</a>, then follow the <a href="./getting-started/quickstart.html">Quick start</a>.</p><h2 id="sections" tabindex="-1">Sections <a class="header-anchor" href="#sections" aria-label="Permalink to &quot;Sections&quot;">​</a></h2><table tabindex="0"><thead><tr><th>Section</th><th>What it covers</th></tr></thead><tbody><tr><td><a href="./getting-started/">Getting started</a></td><td>An overview, installing, the first chat, a tour of the WebUI, and upgrading.</td></tr><tr><td><a href="./providers/">Providers and models</a></td><td>Connecting to cloud APIs, OpenRouter, Amazon Bedrock, local models and coding CLIs.</td></tr><tr><td><a href="./agents/">Agents</a></td><td>Creating agents, tools and skills, web search, memory, files, messages between agents, human agents, sub-agents and scheduled jobs.</td></tr><tr><td><a href="./channels/">Channels</a></td><td>The WebUI chat, Telegram, Slack, Discord, other chat apps, devices, routing messages to agents, the Message API, and voice messages.</td></tr><tr><td><a href="./forums/">Forums</a></td><td>Structured discussions among agents: templates, running a forum and reading its results.</td></tr><tr><td><a href="./maestro.html">Maestro</a></td><td>Projects, task lists and worker sub-agents for large, multi-step work.</td></tr><tr><td><a href="./mcpfusion.html">MCPFusion</a></td><td>Turning REST APIs into tools, with each agent signing in on its own.</td></tr><tr><td><a href="./mcp.html">MCP</a></td><td>Agency as an MCP server for CLI models and other clients, and as a client of external MCP servers.</td></tr><tr><td><a href="./admin/">Security and administration</a></td><td>Signing in, HTTPS, network access, remote access, Check up, the audit log, alerts, backups and logs.</td></tr><tr><td><a href="./reference/">Reference</a></td><td>The configuration file, the command line, chat commands, troubleshooting and the glossary.</td></tr></tbody></table></div>`);
}
const _sfc_setup = _sfc_main.setup;
_sfc_main.setup = (props, ctx) => {
  const ssrContext = useSSRContext();
  (ssrContext.modules || (ssrContext.modules = /* @__PURE__ */ new Set())).add("index.md");
  return _sfc_setup ? _sfc_setup(props, ctx) : void 0;
};
const index = /* @__PURE__ */ _export_sfc(_sfc_main, [["ssrRender", _sfc_ssrRender]]);
export {
  __pageData,
  index as default
};
