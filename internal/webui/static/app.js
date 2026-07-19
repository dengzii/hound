import { App } from "./components/App.js";
import { html, render } from "./ui.js";

render(html`<${App} />`, document.querySelector("#app"));
