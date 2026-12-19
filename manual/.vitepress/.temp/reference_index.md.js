import { ssrRenderAttrs } from "vue/server-renderer";
import { useSSRContext } from "vue";
import { _ as _export_sfc } from "./plugin-vue_export-helper.1tPrXgE0.js";
const __pageData = JSON.parse('{"title":"Reference","description":"","frontmatter":{},"headers":[],"relativePath":"reference/index.md","filePath":"reference/index.md"}');
const _sfc_main = { name: "reference/index.md" };
function _sfc_ssrRender(_ctx, _push, _parent, _attrs, $props, $setup, $data, $options) {
  _push(`<div${ssrRenderAttrs(_attrs)}><h1 id="reference" tabindex="-1">Reference <a class="header-anchor" href="#reference" aria-label="Permalink to &quot;Reference&quot;">​</a></h1><p>This section is for looking things up: the configuration file, the commands, common problems and the terms used in this manual.</p><h2 id="pages-in-this-section" tabindex="-1">Pages in this section <a class="header-anchor" href="#pages-in-this-section" aria-label="Permalink to &quot;Pages in this section&quot;">​</a></h2><table tabindex="0"><thead><tr><th>Page</th><th>What it covers</th></tr></thead><tbody><tr><td><a href="./configuration.html">Configuration file</a></td><td>Where <code>config.json</code> is, how changes are applied, secret references, and what each top-level section controls.</td></tr><tr><td><a href="./cli.html">Command line</a></td><td>Every <code>agency</code> command and its main options.</td></tr><tr><td><a href="./chat-commands.html">Chat commands</a></td><td>Every command a person can type in a chat, such as <code>/status</code>, <code>/model</code> and <code>/cancel</code>.</td></tr><tr><td><a href="./troubleshooting.html">Troubleshooting</a></td><td>A service that does not start, an unreachable WebUI, unavailable models, agents without tools, channels that do not deliver, and Check up rows.</td></tr><tr><td><a href="./glossary.html">Glossary</a></td><td>The terms used in Agency and this manual.</td></tr></tbody></table><p>For installing and first steps, see <a href="./../getting-started/">Getting started</a>.</p></div>`);
}
const _sfc_setup = _sfc_main.setup;
_sfc_main.setup = (props, ctx) => {
  const ssrContext = useSSRContext();
  (ssrContext.modules || (ssrContext.modules = /* @__PURE__ */ new Set())).add("reference/index.md");
  return _sfc_setup ? _sfc_setup(props, ctx) : void 0;
};
const index = /* @__PURE__ */ _export_sfc(_sfc_main, [["ssrRender", _sfc_ssrRender]]);
export {
  __pageData,
  index as default
};
