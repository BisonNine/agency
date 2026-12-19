import { ssrRenderAttrs } from "vue/server-renderer";
import { useSSRContext } from "vue";
import { _ as _export_sfc } from "./plugin-vue_export-helper.1tPrXgE0.js";
const __pageData = JSON.parse('{"title":"Getting started","description":"","frontmatter":{},"headers":[],"relativePath":"getting-started/index.md","filePath":"getting-started/index.md"}');
const _sfc_main = { name: "getting-started/index.md" };
function _sfc_ssrRender(_ctx, _push, _parent, _attrs, $props, $setup, $data, $options) {
  _push(`<div${ssrRenderAttrs(_attrs)}><h1 id="getting-started" tabindex="-1">Getting started <a class="header-anchor" href="#getting-started" aria-label="Permalink to &quot;Getting started&quot;">​</a></h1><p>This section takes you from nothing to a working assistant you can chat with.</p><h2 id="pages-in-this-section" tabindex="-1">Pages in this section <a class="header-anchor" href="#pages-in-this-section" aria-label="Permalink to &quot;Pages in this section&quot;">​</a></h2><table tabindex="0"><thead><tr><th>Page</th><th>What it covers</th></tr></thead><tbody><tr><td><a href="./overview.html">Overview</a></td><td>What Agency does, the main ideas, and what it needs to run.</td></tr><tr><td><a href="./install.html">Installing Agency</a></td><td>The three ways to install, the admin account, and installing on a headless host.</td></tr><tr><td><a href="./quickstart.html">Quick start</a></td><td>Signing in, the setup wizard, giving your agent tools, and your first chat.</td></tr><tr><td><a href="./webui-tour.html">A tour of the WebUI</a></td><td>Every page in the sidebar, what it is for, and where the manual covers it.</td></tr><tr><td><a href="./upgrading.html">Upgrading</a></td><td><code>agency upgrade</code>, what to check after an upgrade, and the changes in 0.6.0 that need action.</td></tr></tbody></table><h2 id="the-short-version" tabindex="-1">The short version <a class="header-anchor" href="#the-short-version" aria-label="Permalink to &quot;The short version&quot;">​</a></h2><ol><li>Install Agency as a service with the one-line installer. See <a href="./install.html">Installing Agency</a>.</li><li>Create the admin account when the installer asks for it.</li><li>Open the WebUI, sign in, and complete the setup wizard.</li><li>On the <strong>Agents</strong> page, give your agent the tools it needs. See <a href="./quickstart.html">Quick start</a>.</li><li>Open <strong>Chat</strong> and send a message.</li></ol><p>When something does not work, see <a href="./../reference/troubleshooting.html">Troubleshooting</a>.</p></div>`);
}
const _sfc_setup = _sfc_main.setup;
_sfc_main.setup = (props, ctx) => {
  const ssrContext = useSSRContext();
  (ssrContext.modules || (ssrContext.modules = /* @__PURE__ */ new Set())).add("getting-started/index.md");
  return _sfc_setup ? _sfc_setup(props, ctx) : void 0;
};
const index = /* @__PURE__ */ _export_sfc(_sfc_main, [["ssrRender", _sfc_ssrRender]]);
export {
  __pageData,
  index as default
};
