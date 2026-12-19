package server

import (
	_ "embed"
	"net/http"
)

// app.js: the frames' small script. Pages work as plain forms without it; it adds the
// Defer all confirmation, opens OAuth consent pages in their own window (sending the
// page's frame CSRF token with that JSON post), and keeps a New email draft across a
// layout change.
const appScript = `(function () {
  "use strict";
  document.addEventListener("submit", function (e) {
    var f = e.target;
    if (f.dataset.confirm && !window.confirm(f.dataset.confirm)) { e.preventDefault(); return; }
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
  // New email: a layout change (Customize, Done, opening a setup, a panel's buttons)
  // loads the page again from its address, which would drop what was typed. Just before
  // it does, the draft goes into this tab's session storage (cleared when the tab closes)
  // and comes back when the page opens again; Send clears it. Fields of a hidden panel
  // stay kept until the panel is shown. Where the browser allows no storage, the page
  // asks before it drops a changed draft.
  var compose = document.getElementById("compose-form");
  if (compose) { keepDraft(compose); }
  function keepDraft(form) {
    var slot = "togavsu-email-draft", where = form.getAttribute("data-draft") || "";
    var store = null;
    try { store = window.sessionStorage; store.getItem(slot); } catch (err) { store = null; }
    function key(el) { return el.type === "checkbox" ? el.name + "=" + el.value : el.name; }
    function read(el) { return el.type === "checkbox" ? el.checked : el.value; }
    function fields() { return document.querySelectorAll('[form="compose-form"][name]'); }
    var initial = {}, kept = {}, list = fields(), i;
    for (i = 0; i < list.length; i++) { initial[key(list[i])] = read(list[i]); }
    if (store) {
      try {
        var saved = JSON.parse(store.getItem(slot) || "null");
        if (saved && saved.where === where && saved.values) { kept = saved.values; }
        store.removeItem(slot);
      } catch (err) { kept = {}; }
    }
    for (i = 0; i < list.length; i++) {
      var k = key(list[i]);
      if (Object.prototype.hasOwnProperty.call(kept, k)) {
        if (list[i].type === "checkbox") { list[i].checked = kept[k] === true; } else { list[i].value = kept[k]; }
      }
    }
    function current() {
      var out = {}, now = fields(), changed = false, j;
      for (var name in kept) { if (Object.prototype.hasOwnProperty.call(kept, name)) { out[name] = kept[name]; changed = true; } }
      for (j = 0; j < now.length; j++) {
        var v = read(now[j]);
        out[key(now[j])] = v;
        if (initial[key(now[j])] !== v) { changed = true; }
      }
      return changed ? out : null;
    }
    function leaving(e) {
      var values = current();
      if (!values) { return; }
      if (store) {
        try { store.setItem(slot, JSON.stringify({ where: where, values: values })); return; } catch (err) { /* asks below */ }
      }
      if (!window.confirm("This email isn't sent. Changing the layout clears what you typed. Change it anyway?")) { e.preventDefault(); }
    }
    document.addEventListener("submit", function (e) {
      var f = e.target;
      if (f === form) { if (store) { try { store.removeItem(slot); } catch (err) { /* nothing kept */ } } return; }
      if ((f.getAttribute("action") || "").indexOf("/layout/") >= 0) { leaving(e); }
    });
    document.addEventListener("click", function (e) {
      var a = e.target && e.target.closest ? e.target.closest("#edit-layout, #edit-done") : null;
      if (a) { leaving(e); }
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
