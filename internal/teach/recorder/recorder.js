(() => {
  const NONCE = "__HUGO_TEACH_NONCE__";
  const CONTROL_TOKEN = "__HUGO_TEACH_CONTROL_TOKEN__";
  const BINDING = window.__hugoTeach;
  const STRINGIFY = JSON.stringify;

  if (typeof BINDING !== "function") {
    return;
  }

  // Guard against double-injection using a non-configurable, non-enumerable
  // boolean marker with zero secret value; NONCE and CONTROL_TOKEN never touch
  // window, document, or any serialized JS object.
  if (window.__hugoTeachActive === true) {
    return;
  }
  Object.defineProperty(window, "__hugoTeachActive", {
    configurable: false,
    enumerable: false,
    writable: false,
    value: true,
  });

  let stopped = false;
  let protectedMode = false;
  let pendingInput = null;
  let pendingTimer = null;

  const protectedElements = new WeakSet();
  const sensitiveSent = new WeakSet();
  const lastFlushedValue = new WeakMap();

  const SENSITIVE_AUTOCOMPLETE = new Set([
    "current-password",
    "new-password",
    "one-time-code",
    "cc-number",
    "cc-csc",
    "cc-exp",
    "cc-exp-month",
    "cc-exp-year",
    "cc-name",
    "cc-given-name",
    "cc-additional-name",
    "cc-family-name",
    "cc-type",
  ]);

  const SENSITIVE_RE =
    /\b(?:password|passwd|passphrase|passcode|pwd|pass|otp|totp|mfa|2fa|pin|token|secret|apikey|api key|private key|access key|client secret|signing key|credential|credentials|credit card|card number|card num|cc number|cc num|cvv|cvc|cvn|csc|security code|ssn|social security|tax id|routing number|routing num|account number|account num|bank account|iban|swift|one time code|verification code|auth code)\b/i;

  const LANDMARK_ROLES = new Set([
    "dialog",
    "alertdialog",
    "navigation",
    "main",
    "form",
    "region",
    "complementary",
    "banner",
    "contentinfo",
    "table",
    "tabpanel",
    "search",
  ]);

  const ALLOWED_KEYS = new Set(["Enter", "Escape", "Tab"]);

  const normalizeForMatch = (s) => {
    if (!s || typeof s !== "string") return "";
    return s
      .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
      .replace(/[_\-./]+/g, " ")
      .replace(/\s+/g, " ")
      .trim();
  };

  const clamp = (s, maxLen) => {
    if (!s || typeof s !== "string") return "";
    const trimmed = s.replace(/\s+/g, " ").trim();
    return trimmed.length > maxLen ? trimmed.slice(0, maxLen) : trimmed;
  };

  const send = (payload) => {
    if (stopped) return;
    try {
      // Prefix NONCE outside JSON so Object.prototype.nonce setters or
      // Object.prototype.toJSON traps can never observe the session secret.
      BINDING(NONCE + "\n" + STRINGIFY(payload, (k, v) => v));
    } catch (_) {
      // Never disrupt host page execution.
    }
  };

  const getLabelText = (el) => {
    if (!el || el.nodeType !== 1) return "";
    try {
      if (el.labels && el.labels.length > 0) {
        const parts = [];
        for (let i = 0; i < el.labels.length; i++) {
          const t = clamp(el.labels[i].innerText || el.labels[i].textContent || "", 120);
          if (t) parts.push(t);
        }
        if (parts.length > 0) return parts.join(" ");
      }
      if (el.id) {
        const escaped = typeof CSS !== "undefined" && CSS.escape ? CSS.escape(el.id) : el.id.replace(/"/g, '\\"');
        const lbl = document.querySelector(`label[for="${escaped}"]`);
        if (lbl) {
          const t = clamp(lbl.innerText || lbl.textContent || "", 120);
          if (t) return t;
        }
      }
      const parentLabel = el.closest("label");
      if (parentLabel) {
        const clone = parentLabel.cloneNode(true);
        const inputs = clone.querySelectorAll("input,textarea,select");
        for (let i = 0; i < inputs.length; i++) {
          inputs[i].remove();
        }
        const t = clamp(clone.innerText || clone.textContent || "", 120);
        if (t) return t;
      }
    } catch (_) {}
    return "";
  };

  const getAriaLabelledByText = (el) => {
    if (!el || el.nodeType !== 1) return "";
    try {
      const ids = (el.getAttribute("aria-labelledby") || "").trim();
      if (!ids) return "";
      const parts = [];
      for (const id of ids.split(/\s+/)) {
        const ref = document.getElementById(id);
        if (ref) {
          const t = clamp(ref.innerText || ref.textContent || "", 120);
          if (t) parts.push(t);
        }
      }
      return clamp(parts.join(" "), 120);
    } catch (_) {
      return "";
    }
  };

  const isFormTextControl = (el) => {
    if (!el || el.nodeType !== 1) return false;
    const tag = (el.tagName || "").toUpperCase();
    if (tag === "TEXTAREA") return true;
    if (tag === "INPUT") {
      const t = ((el.getAttribute("type") || el.type || "text") + "").toLowerCase();
      return !["button", "submit", "reset", "image", "checkbox", "radio", "file", "hidden"].includes(t);
    }
    return Boolean(el.isContentEditable);
  };

  const isProtectedElement = (el) => {
    if (!el || el.nodeType !== 1) return false;
    let cur = el;
    while (cur && cur.nodeType === 1) {
      if (protectedElements.has(cur)) return true;
      cur = cur.parentElement;
    }
    return false;
  };

  const isValueBearingControl = (el) => {
    if (!el || el.nodeType !== 1) return false;
    const tag = (el.tagName || "").toUpperCase();
    if (tag === "TEXTAREA" || tag === "SELECT") return true;
    if (tag === "INPUT") {
      const t = ((el.getAttribute("type") || el.type || "text") + "").toLowerCase();
      return !["button", "submit", "reset", "image"].includes(t);
    }
    if (el.isContentEditable) return true;
    const role = (el.getAttribute("role") || "").toLowerCase().trim();
    return ["textbox", "searchbox", "combobox", "spinbutton"].includes(role);
  };

  const isSensitive = (el) => {
    if (!el || el.nodeType !== 1) return false;
    if (isProtectedElement(el)) return true;

    try {
      const attrType = (el.getAttribute("type") || "").toLowerCase().trim();
      const propType = (typeof el.type === "string" ? el.type : "").toLowerCase().trim();
      if (attrType === "password" || propType === "password") {
        return true;
      }

      if (el.getAttribute("data-sensitive") === "true" || el.closest('[data-sensitive="true"]')) {
        return true;
      }

      if (!isValueBearingControl(el)) {
        return false;
      }

      if (typeof window.getComputedStyle === "function") {
        const style = window.getComputedStyle(el);
        const wts = style && (style.webkitTextSecurity || style.getPropertyValue("-webkit-text-security"));
        if (wts && wts !== "none") {
          return true;
        }
      }

      const ac = (el.getAttribute("autocomplete") || "").toLowerCase().trim();
      if (ac) {
        for (const token of ac.split(/\s+/)) {
          if (SENSITIVE_AUTOCOMPLETE.has(token)) {
            return true;
          }
        }
      }

      const haystack = normalizeForMatch(
        [
          el.getAttribute("name") || "",
          el.id || "",
          ac,
          el.getAttribute("placeholder") || "",
          el.getAttribute("aria-label") || "",
          el.getAttribute("data-testid") || "",
          el.getAttribute("data-test") || "",
          getLabelText(el),
          getAriaLabelledByText(el),
        ].join(" ")
      );
      if (haystack && SENSITIVE_RE.test(haystack)) {
        return true;
      }
    } catch (_) {}

    return false;
  };

  const implicitRole = (el) => {
    if (!el || el.nodeType !== 1) return "";
    const explicit = (el.getAttribute("role") || "").trim().split(/\s+/)[0];
    if (explicit) return explicit.toLowerCase();

    const tag = (el.tagName || "").toLowerCase();
    switch (tag) {
      case "a":
        return el.hasAttribute("href") ? "link" : "generic";
      case "button":
      case "summary":
        return "button";
      case "textarea":
        return "textbox";
      case "select":
        return el.multiple || el.size > 1 ? "listbox" : "combobox";
      case "input": {
        const t = ((el.getAttribute("type") || el.type || "text") + "").toLowerCase();
        switch (t) {
          case "button":
          case "submit":
          case "reset":
          case "image":
            return "button";
          case "checkbox":
            return "checkbox";
          case "radio":
            return "radio";
          case "search":
            return "searchbox";
          case "number":
            return "spinbutton";
          case "range":
            return "slider";
          default:
            return "textbox";
        }
      }
      case "img":
        return "img";
      case "nav":
        return "navigation";
      case "main":
        return "main";
      case "dialog":
        return "dialog";
      case "form":
        return "form";
      case "aside":
        return "complementary";
      case "header":
        return "banner";
      case "footer":
        return "contentinfo";
      case "section":
        return "region";
      case "table":
        return "table";
      case "tr":
        return "row";
      case "td":
        return "cell";
      case "th":
        return "columnheader";
      case "ul":
      case "ol":
        return "list";
      case "li":
        return "listitem";
      case "h1":
      case "h2":
      case "h3":
      case "h4":
      case "h5":
      case "h6":
        return "heading";
      default:
        return tag;
    }
  };

  const accessibleName = (el) => {
    if (!el || el.nodeType !== 1) return "";
    const labelledBy = getAriaLabelledByText(el);
    if (labelledBy) return labelledBy;

    const ariaLabel = clamp(el.getAttribute("aria-label") || "", 120);
    if (ariaLabel) return ariaLabel;

    const label = getLabelText(el);
    if (label) return label;

    const tag = (el.tagName || "").toUpperCase();
    if (tag === "INPUT") {
      const t = ((el.getAttribute("type") || el.type || "text") + "").toLowerCase();
      if (t === "button" || t === "submit" || t === "reset") {
        const btnVal = clamp(el.value || "", 120);
        if (btnVal) return btnVal;
      }
      if (t === "image") {
        const alt = clamp(el.getAttribute("alt") || "", 120);
        if (alt) return alt;
      }
      // Never fall back to el.value on text/password/secret inputs.
      return clamp(el.getAttribute("placeholder") || el.getAttribute("title") || "", 120);
    }

    if (tag === "TEXTAREA" || tag === "SELECT") {
      return clamp(el.getAttribute("placeholder") || el.getAttribute("title") || "", 120);
    }

    if (tag === "IMG") {
      return clamp(el.getAttribute("alt") || el.getAttribute("title") || "", 120);
    }

    if (el.isContentEditable) {
      return clamp(el.getAttribute("placeholder") || el.getAttribute("title") || "", 120);
    }

    const txt = clamp(el.innerText || el.textContent || "", 120);
    if (txt) return txt;

    return clamp(el.getAttribute("title") || "", 120);
  };

  const escapeAttr = (val) => val.replace(/\\/g, "\\\\").replace(/"/g, '\\"');
  const escapeIdent = (val) => {
    if (typeof CSS !== "undefined" && typeof CSS.escape === "function") {
      return CSS.escape(val);
    }
    return val.replace(/([^a-zA-Z0-9_-])/g, "\\$1");
  };

  const isUnique = (selector) => {
    try {
      return document.querySelectorAll(selector).length === 1;
    } catch (_) {
      return false;
    }
  };

  const uniqueSelector = (el) => {
    if (!el || el.nodeType !== 1) return "";
    try {
      if (el.id) {
        const byID = "#" + escapeIdent(el.id);
        if (isUnique(byID)) return byID;
      }
      for (const attr of ["data-testid", "data-test", "data-test-id", "data-cy"]) {
        const v = el.getAttribute(attr);
        if (v) {
          const sel = `[${attr}="${escapeAttr(v)}"]`;
          if (isUnique(sel)) return sel;
        }
      }
      const tag = (el.tagName || "").toLowerCase();
      const nameAttr = el.getAttribute("name");
      if (nameAttr && ["input", "select", "textarea", "button"].includes(tag)) {
        const sel = `${tag}[name="${escapeAttr(nameAttr)}"]`;
        if (isUnique(sel)) return sel;
      }
      const ariaLabel = el.getAttribute("aria-label");
      if (ariaLabel && ariaLabel.length <= 80 && !/[\r\n]/.test(ariaLabel)) {
        const sel = `${tag}[aria-label="${escapeAttr(ariaLabel)}"]`;
        if (isUnique(sel)) return sel;
      }

      const segments = [];
      let cur = el;
      let depth = 0;
      while (cur && cur.nodeType === 1 && depth < 6) {
        const curTag = (cur.tagName || "").toLowerCase();
        if (curTag === "html" || curTag === "body") {
          segments.unshift(curTag);
          break;
        }
        if (cur.id) {
          const idSel = "#" + escapeIdent(cur.id);
          if (isUnique(idSel)) {
            segments.unshift(idSel);
            break;
          }
        }
        let nth = 1;
        let sib = cur.previousElementSibling;
        while (sib) {
          if ((sib.tagName || "").toLowerCase() === curTag) nth++;
          sib = sib.previousElementSibling;
        }
        let hasSameTagSibling = nth > 1;
        if (!hasSameTagSibling) {
          let next = cur.nextElementSibling;
          while (next) {
            if ((next.tagName || "").toLowerCase() === curTag) {
              hasSameTagSibling = true;
              break;
            }
            next = next.nextElementSibling;
          }
        }
        segments.unshift(hasSameTagSibling ? `${curTag}:nth-of-type(${nth})` : curTag);
        const candidate = segments.join(" > ");
        if (isUnique(candidate)) return candidate;
        cur = cur.parentElement;
        depth++;
      }
      return segments.join(" > ");
    } catch (_) {
      return "";
    }
  };

  const landmarks = (el) => {
    const out = [];
    let cur = el ? el.parentElement : null;
    while (cur && cur.nodeType === 1 && out.length < 8) {
      const role = implicitRole(cur);
      if (LANDMARK_ROLES.has(role)) {
        const tag = (cur.tagName || "").toLowerCase();
        let lmName = getAriaLabelledByText(cur) || clamp(cur.getAttribute("aria-label") || "", 80);
        if (!lmName && tag === "table") {
          const cap = cur.querySelector("caption");
          if (cap) lmName = clamp(cap.innerText || cap.textContent || "", 80);
        }
        if (!lmName && (role === "dialog" || role === "alertdialog")) {
          const heading = cur.querySelector("h1,h2,h3,[role='heading']");
          if (heading) lmName = clamp(heading.innerText || heading.textContent || "", 80);
        }
        // Only include form/region/table landmarks if they have an accessible name.
        if (lmName || !["form", "region", "table"].includes(role)) {
          out.unshift(lmName ? `${role} '${lmName}'` : role);
        }
      }
      cur = cur.parentElement;
    }
    return out;
  };

  const describe = (el) => {
    if (!el || el.nodeType !== 1) return { role: "", name: "" };
    const tag = (el.tagName || "").toUpperCase();
    const role = implicitRole(el);
    const name = accessibleName(el);
    const label = getLabelText(el);
    const testID =
      el.getAttribute("data-testid") ||
      el.getAttribute("data-test") ||
      el.getAttribute("data-test-id") ||
      el.getAttribute("data-cy") ||
      "";
    const css = uniqueSelector(el);
    const anc = landmarks(el);

    let text = "";
    if (!isFormTextControl(el) && tag !== "SELECT" && tag !== "INPUT" && tag !== "TEXTAREA") {
      text = clamp(el.innerText || el.textContent || "", 120);
    }

    const target = {
      role,
      name,
    };
    if (text) target.text = text;
    if (testID) target.test_id = testID;
    if (css) target.css = css;
    if (anc.length > 0) target.ancestors = anc;
    if (label) target.label = label;
    return target;
  };

  const fieldMeta = (el) => {
    if (!el || el.nodeType !== 1) return undefined;
    const meta = {};
    const inputType = (el.getAttribute("type") || (typeof el.type === "string" ? el.type : "") || "").trim();
    const name = (el.getAttribute("name") || "").trim();
    const id = (el.id || "").trim();
    const ac = (el.getAttribute("autocomplete") || "").trim();
    const ph = (el.getAttribute("placeholder") || "").trim();
    const al = (el.getAttribute("aria-label") || "").trim();
    if (inputType) meta.input_type = inputType.slice(0, 64);
    if (name) meta.name = name.slice(0, 128);
    if (id) meta.id = id.slice(0, 128);
    if (ac) meta.autocomplete = ac.slice(0, 128);
    if (ph) meta.placeholder = ph.slice(0, 128);
    if (al) meta.aria_label = al.slice(0, 128);
    return Object.keys(meta).length > 0 ? meta : undefined;
  };

  const readNonSensitiveValue = (el) => {
    if (!el || isSensitive(el)) return "";
    if (el.isContentEditable) {
      return (el.innerText || el.textContent || "").slice(0, 4096);
    }
    return typeof el.value === "string" ? el.value.slice(0, 4096) : "";
  };

  const flushPendingInput = () => {
    if (pendingTimer !== null) {
      clearTimeout(pendingTimer);
      pendingTimer = null;
    }
    if (!pendingInput) return;
    const item = pendingInput;
    pendingInput = null;
    if (stopped || protectedMode || isProtectedElement(item.el)) {
      return;
    }
    if (isSensitive(item.el)) {
      if (!sensitiveSent.has(item.el)) {
        sensitiveSent.add(item.el);
        send({
          kind: "input",
          url: item.url,
          target: describe(item.el),
          value: "",
          sensitive: true,
          meta: fieldMeta(item.el),
        });
      }
      return;
    }
    if (lastFlushedValue.get(item.el) === item.value) {
      return;
    }
    lastFlushedValue.set(item.el, item.value);
    send({
      kind: "input",
      url: item.url,
      target: describe(item.el),
      value: item.value,
      meta: fieldMeta(item.el),
    });
  };

  const markActiveElementProtected = () => {
    try {
      const active = document.activeElement;
      if (active && active !== document.body && active !== document.documentElement) {
        protectedElements.add(active);
      }
    } catch (_) {}
  };

  const onClick = (ev) => {
    if (stopped) return;
    const rawTarget = ev.target && ev.target.nodeType === 1 ? ev.target : ev.target && ev.target.parentElement;
    if (!rawTarget) return;
    const el =
      rawTarget.closest("a,button,input,select,textarea,summary,[role],[onclick],[tabindex]") || rawTarget;

    if (pendingInput && pendingInput.el !== el) {
      flushPendingInput();
    }

    if (protectedMode) {
      protectedElements.add(el);
      return;
    }

    const s = isSensitive(el);
    const payload = {
      kind: "click",
      url: location.href,
      target: describe(el),
      x: Math.round(ev.clientX || 0),
      y: Math.round(ev.clientY || 0),
      meta: fieldMeta(el),
    };
    if (s) {
      payload.sensitive = true;
    }
    send(payload);
  };

  const onInput = (ev) => {
    if (stopped) return;
    const el = ev.target;
    if (!el || el.nodeType !== 1) return;

    if (protectedMode || isProtectedElement(el)) {
      protectedElements.add(el);
      return;
    }

    const tag = (el.tagName || "").toUpperCase();
    if (tag === "SELECT") return;
    if (tag === "INPUT") {
      const t = ((el.getAttribute("type") || el.type || "text") + "").toLowerCase();
      if (t === "checkbox" || t === "radio" || t === "file") return;
    }

    if (isSensitive(el)) {
      if (!sensitiveSent.has(el)) {
        sensitiveSent.add(el);
        send({
          kind: "input",
          url: location.href,
          target: describe(el),
          value: "",
          sensitive: true,
          meta: fieldMeta(el),
        });
      }
      return;
    }

    if (pendingInput && pendingInput.el !== el) {
      flushPendingInput();
    }
    pendingInput = {
      el,
      value: readNonSensitiveValue(el),
      url: location.href,
    };
    if (pendingTimer !== null) clearTimeout(pendingTimer);
    pendingTimer = setTimeout(flushPendingInput, 150);
  };

  const onChange = (ev) => {
    if (stopped) return;
    const el = ev.target;
    if (!el || el.nodeType !== 1) return;

    if (protectedMode || isProtectedElement(el)) {
      protectedElements.add(el);
      return;
    }

    const tag = (el.tagName || "").toUpperCase();
    if (tag === "SELECT") {
      const s = isSensitive(el);
      const payload = {
        kind: "select",
        url: location.href,
        target: describe(el),
        value: s ? "" : (el.value || "").slice(0, 4096),
        meta: fieldMeta(el),
      };
      if (s) payload.sensitive = true;
      send(payload);
      return;
    }

    if (tag === "INPUT") {
      const t = ((el.getAttribute("type") || el.type || "text") + "").toLowerCase();
      if (t === "checkbox" || t === "radio") {
        return;
      }
      if (t === "file") {
        const names = [];
        if (el.files) {
          for (let i = 0; i < el.files.length; i++) {
            if (el.files[i] && el.files[i].name) names.push(el.files[i].name);
          }
        }
        send({
          kind: "upload",
          url: location.href,
          target: describe(el),
          value: names.join(", "),
          meta: fieldMeta(el),
        });
        return;
      }
    }

    if (isSensitive(el)) {
      if (pendingInput && pendingInput.el === el) {
        pendingInput = null;
        if (pendingTimer !== null) {
          clearTimeout(pendingTimer);
          pendingTimer = null;
        }
      }
      if (!sensitiveSent.has(el)) {
        sensitiveSent.add(el);
        send({
          kind: "input",
          url: location.href,
          target: describe(el),
          value: "",
          sensitive: true,
          meta: fieldMeta(el),
        });
      }
      return;
    }

    if (pendingInput && pendingInput.el === el) {
      pendingInput.value = readNonSensitiveValue(el);
      flushPendingInput();
      return;
    }

    const val = readNonSensitiveValue(el);
    if (lastFlushedValue.get(el) === val) {
      return;
    }
    lastFlushedValue.set(el, val);
    send({
      kind: "input",
      url: location.href,
      target: describe(el),
      value: val,
      meta: fieldMeta(el),
    });
  };

  const onBlur = (ev) => {
    if (stopped) return;
    const el = ev.target;
    if (!el || el.nodeType !== 1) return;
    sensitiveSent.delete(el);
    if (pendingInput && pendingInput.el === el) {
      flushPendingInput();
    }
  };

  const onKeyDown = (ev) => {
    if (stopped) return;
    const el = ev.target && ev.target.nodeType === 1 ? ev.target : document.activeElement;
    if (protectedMode || isProtectedElement(el)) {
      if (el && el.nodeType === 1) protectedElements.add(el);
      return;
    }
    if (!ALLOWED_KEYS.has(ev.key)) return;
    flushPendingInput();

    const s = isSensitive(el);
    const payload = {
      kind: "key",
      key: ev.key,
      url: location.href,
      meta: fieldMeta(el),
    };
    if (el && el.nodeType === 1 && el !== document.body && el !== document.documentElement) {
      payload.target = describe(el);
    }
    if (s) payload.sensitive = true;
    send(payload);
  };

  const onNavEvent = () => {
    if (stopped) return;
    if (window !== window.top) return;
    flushPendingInput();
    send({
      kind: "navigate",
      url: location.href,
    });
  };

  const onPageHide = () => {
    flushPendingInput();
  };

  const cleanupListeners = () => {
    removeEventListener("click", onClick, true);
    removeEventListener("input", onInput, true);
    removeEventListener("change", onChange, true);
    removeEventListener("blur", onBlur, true);
    removeEventListener("keydown", onKeyDown, true);
    removeEventListener("popstate", onNavEvent, true);
    removeEventListener("hashchange", onNavEvent, true);
    removeEventListener("pagehide", onPageHide, true);
    removeEventListener("beforeunload", onPageHide, true);
  };

  addEventListener("click", onClick, true);
  addEventListener("input", onInput, true);
  addEventListener("change", onChange, true);
  addEventListener("blur", onBlur, true);
  addEventListener("keydown", onKeyDown, true);
  addEventListener("popstate", onNavEvent, true);
  addEventListener("hashchange", onNavEvent, true);
  addEventListener("pagehide", onPageHide, true);
  addEventListener("beforeunload", onPageHide, true);

  Object.defineProperty(window, "__hugoTeachControl", {
    configurable: false,
    enumerable: false,
    writable: false,
    value: (token, cmd, arg) => {
      if (typeof token !== "string" || token !== CONTROL_TOKEN) return false;
      if (stopped) return false;
      if (cmd === "set_protected") {
        const next = Boolean(arg);
        if (next) {
          if (!protectedMode) {
            flushPendingInput();
          }
          protectedMode = true;
          markActiveElementProtected();
        } else {
          protectedMode = false;
        }
        return true;
      }
      if (cmd === "flush") {
        if (!protectedMode) {
          flushPendingInput();
        }
        return true;
      }
      if (cmd === "stop") {
        if (!protectedMode) {
          flushPendingInput();
        }
        stopped = true;
        cleanupListeners();
        return true;
      }
      return false;
    },
  });
})();
