package server

import (
	_ "embed"
	"net/http"
)

// app.js: the frames' small script. Pages work as plain forms without it; it opens
// OAuth consent pages in their own window (sending the page's frame CSRF token with that
// JSON post), and keeps what was typed across a layout change. The staff frame is
// sandboxed without same-origin and without modals, so the script uses no browser
// storage and no confirm dialog: the typed fields go to the module with the layout
// change, and the module draws them back (keep.go).
const appScript = `(function () {
  "use strict";
  document.addEventListener("submit", function (e) {
    var f = e.target;
    if (f.hasAttribute("data-oauth")) {
      e.preventDefault();
      var body = {}; new FormData(f).forEach(function (v, k) { body[k] = v; });
      if (e.submitter && e.submitter.name) { body[e.submitter.name] = e.submitter.value; }
      start(body);
    }
  });
  document.addEventListener("click", function (e) {
    var id = e.target.getAttribute && e.target.getAttribute("data-oauth-reconnect");
    if (id) { start({ account_id: id }); }
  });
  // New email and File email: a layout change (Customize, Done, opening a setup, a
  // panel's buttons) loads the page again from its address, which would drop what was
  // typed. Each field marked data-keep goes with the change as keep.<name>: added to a
  // layout form as it is sent, or, for the Customize and Done links, sent in a small
  // form to /layout/keep that then opens the link. A kept field whose panel is hidden
  // comes back as a carrier (data-carry) and goes on with the next change.
  var box = document.getElementById("layout-keep");
  if (box) { keepAcross(box); }
  function keepAcross(box) {
    function values() {
      var out = {}, list = document.querySelectorAll("[data-keep]"), i, el, name;
      for (i = 0; i < list.length; i++) {
        el = list[i]; name = el.getAttribute("data-keep");
        if (el.hasAttribute("data-carry") && !Object.prototype.hasOwnProperty.call(out, name)) { out[name] = el.value; }
      }
      for (i = 0; i < list.length; i++) {
        el = list[i]; name = el.getAttribute("data-keep");
        if (!el.hasAttribute("data-carry")) { out[name] = el.type === "checkbox" ? (el.checked ? "1" : "") : el.value; }
      }
      return out;
    }
    function put(form, name, value) {
      var input = document.createElement("input");
      input.type = "hidden"; input.name = name; input.value = value;
      form.appendChild(input);
    }
    function add(form) {
      var vals = values();
      put(form, "keep_page", box.getAttribute("data-page") || "");
      put(form, "keep_where", box.getAttribute("data-where") || "");
      for (var name in vals) { if (Object.prototype.hasOwnProperty.call(vals, name)) { put(form, "keep." + name, vals[name]); } }
    }
    document.addEventListener("submit", function (e) {
      var f = e.target;
      if ((f.getAttribute("action") || "").indexOf("/layout/") >= 0) { add(f); }
    });
    document.addEventListener("click", function (e) {
      var a = e.target && e.target.closest ? e.target.closest("#edit-layout, #edit-done") : null;
      if (!a) { return; }
      var href = a.getAttribute("href") || "";
      var held = document.querySelector('input[name="context"]');
      var ctx = new URLSearchParams(href.split("?")[1] || "").get("context") || (held ? held.value : "");
      var csrf = document.querySelector('input[name="csrf"]');
      if (!ctx) { return; }
      e.preventDefault();
      var f = document.createElement("form");
      f.method = "post"; f.action = box.getAttribute("data-action");
      put(f, "context", ctx); put(f, "csrf", csrf ? csrf.value : ""); put(f, "next", href);
      add(f);
      document.body.appendChild(f);
      f.submit();
    });
  }
  function start(body) {
    var ctx = new URLSearchParams(window.location.search).get("context") || "";
    // The core refuses a signed-in frame write without this page's frame CSRF token,
    // which the page's forms carry in their hidden csrf field; a JSON post sends it as
    // the X-CSRF-Token header.
    var tok = document.querySelector('input[name="csrf"]');
    delete body.csrf;
    fetch(window.location.pathname.replace(/\/[^\/]*$/, "") + "/api/oauth/start?context=" + encodeURIComponent(ctx), {
      method: "POST", headers: { "Content-Type": "application/json", "X-CSRF-Token": tok ? tok.value : "" }, body: JSON.stringify(body)
    }).then(function (r) { return r.json(); }).then(function (res) {
      if (res.url) { window.open(res.url, "_blank", "noopener"); } else { window.alert(res.detail || "The sign-in could not start."); }
    });
  }
})();
`

func appJS(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(appScript))
}

// openAPIDoc describes the module's API for bots, the add-in and integrators. The core
// turns each operation into an MCP tool, so every /api/ route is in it (openapi_test.go).
//
//go:embed openapi.json
var openAPIDoc []byte

// OpenAPI returns the module's API description (served at /m/email/api/openapi.json).
func OpenAPI() []byte { return openAPIDoc }

func openAPI(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(openAPIDoc)
}
