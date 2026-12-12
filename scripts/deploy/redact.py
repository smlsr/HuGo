#!/usr/bin/env python3
"""Fail-closed, zero-recursion, O(N) stderr credential redactor (CR-002)."""
import os, re, sys

REDACTED, PEM = "<redacted-token>", "<redacted-pem>"
KEY_WORDS = (
    r"password|passwd|pwd|token|secret|api[_-]?key|auth[_-]?string|private[_-]?key|"
    r"signing[_-]?key|admin[_-]?key|credentials?|dsn|database[_-]?url|redis[_-]?url|"
    r"jwk|proxy-authorization|authorization|set-cookie|cookie|x-api-key|x-bf-vk"
)
HEADER_RE = re.compile(r"proxy-authorization|authorization|set-cookie|cookie|x-api-key|x-bf-vk", re.I)
PEM_BEGIN = re.compile(r"-----BEGIN ([A-Z0-9 ]+)-----")
URL_RE = re.compile(r"(?<![A-Za-z0-9+.-])([A-Za-z][A-Za-z0-9+.-]*:(?://|\\\/\\\/))([^\s/?#'\"<>()\[\]{}\\]+)")
BEARER_RE = re.compile(r"(?i)\b(Bearer|Basic)[ \t]+(?:[^\s'\"\\,;}\])<]|\\[^\s'\"])+")
TOKEN_RE = re.compile(
    r"\b(?:ya29\.[A-Za-z0-9._-]+|eyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*|"
    r"(?:gh[pousr]_[A-Za-z0-9_]{10,}|github_pat_[A-Za-z0-9_]{10,}|AKIA[0-9A-Z]{16}|AIza[0-9A-Za-z_-]{20,}|sk-[A-Za-z0-9_-]{16,}|xox[baprs]-[0-9A-Za-z-]{10,})\b)"
)
EMAIL_RE = re.compile(r"(?<![A-Za-z0-9._%+-])[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b")
ASSIGN_RE = re.compile(
    r"(?:(?P<oq>\\{0,7}['\"])|(?<![A-Za-z0-9_.-]))(?P<key>[A-Za-z0-9_.-]+)(?P<cq>\\{0,7}['\"])?[ \t]*[:=][ \t]*"
    r"|(?:^|(?<=[\s(\[{,;|]))(?P<flag>--?[A-Za-z][A-Za-z0-9_.-]+)[ \t]+",
)
BARE_VALUE = re.compile(r"(?:[^\s,;}\])&'\"\\]|\\[^\s'\"])+")
JSON_KEEP = re.compile(r"(?:null|true|false)(?=[ \t]*(?:[,}\]\r\n]|$))")
JSON_DELIM, FLAG_NEXT = re.compile(r"[ \t]*(?:[,}\]\r\n]|$)"), re.compile(r"--[A-Za-z]")
_SECRET_RE = None


def _secret_re():
    global _SECRET_RE
    if _SECRET_RE is None:
        names = []
        try:
            with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "secrets", "manifest.yaml"), encoding="utf-8") as fh:
                names = [re.escape(m.group(1)) for ln in fh if (m := re.match(r"^\s*-?\s*(?:key|env_var|secret_id)\s*:\s*[\"']?([A-Za-z0-9_.-]+)[\"']?\s*$", ln))]
        except OSError:
            pass
        _SECRET_RE = re.compile("|".join([KEY_WORDS] + sorted(set(names), key=len, reverse=True)), re.I)
    return _SECRET_RE


def _scrub_pem(text):
    out, pos = [], 0
    while (m := PEM_BEGIN.search(text, pos)):
        out.append(text[pos:m.start()] + PEM)
        end_mark = f"-----END {m.group(1)}-----"
        if (end := text.find(end_mark, m.end())) < 0: return "".join(out)
        pos = end + len(end_mark)
    return "".join(out) + text[pos:]


def _scrub_url(text):
    sec = _secret_re()
    def repl(m):
        scheme, auth = m.group(1), m.group(2)
        if "@" not in auth: return m.group(0)
        limit = next((s.start() for s in re.finditer(r"[,;&]", auth) if (n := ASSIGN_RE.match(auth, s.end())) and n.group("key") and sec.search(n.group("key"))), len(auth))
        at = auth.rfind("@", 0, limit)
        return f"{scheme}<redacted-credentials>{auth[at:]}" if at >= 0 else m.group(0)
    return URL_RE.sub(repl, text)


def _scan_balanced(text, i, stop_nl=False, until_q=None):
    n, depth, q = len(text), 0, until_q
    while i < n:
        c = text[i]
        if q:
            if q == '"' and c == "\\": i += 2; continue
            if c == q:
                if until_q: return i
                q = None
        elif stop_nl and c in "\r\n" and depth == 0: return i
        elif c == '"' or (c == "'" and (i == 0 or not (text[i - 1].isalnum() or text[i - 1] == "_"))): q = c
        elif c in "{[": depth += 1
        elif c in "}]":
            if depth: depth -= 1
            if not stop_nl and depth == 0: return i + 1
        i += 1
    return -1 if until_q else n


def _scan_value(text, pos):
    n = len(text)
    if pos >= n: return None
    if text.startswith(('\\"', "\\'"), pos):
        q, j = text[pos + 1], pos + 2
        while (j := text.find(q, j)) >= 0:
            run = 0
            while j - 1 - run >= pos and text[j - 1 - run] == "\\": run += 1
            if run % 4 == 1: return text[pos:pos + 2], j - 1, text[pos:pos + 2], j + 1
            if run % 2 == 0: return text[pos:pos + 2], j, "", j
            j += 1
        return text[pos:pos + 2], n, "", n
    c = text[pos]
    if c in ("'", '"'):
        j = _scan_balanced(text, pos + 1, until_q=c)
        return (c, j, c, j + 1) if j >= 0 else (c, n, "", n)
    if c in ("{", "["): e = _scan_balanced(text, pos); return "", e, "", e
    return ("", m.end(), "", m.end()) if (m := BARE_VALUE.match(text, pos)) else None


def _scrub_assignments(text):
    sec, out, pos, n = _secret_re(), [], 0, len(text)
    while (m := ASSIGN_RE.search(text, pos)):
        key, flag = m.group("key"), m.group("flag")
        out.append(text[pos:m.end()]); pos = m.end()
        if not sec.search(key or flag): continue
        if flag:
            val = None if (pos >= n or text[pos] in "\r\n" or FLAG_NEXT.match(text, pos)) else _scan_value(text, pos)
        else:
            oq, cq, is_hdr = m.group("oq") or "", m.group("cq") or "", bool(HEADER_RE.search(key))
            if oq and cq == oq:
                if JSON_KEEP.match(text, pos) or pos >= n or text[pos] in ",}]\r\n": continue
                if len(oq) <= 2 and (text[pos] in "'\"[{" or text.startswith(('\\"', "\\'"), pos)): val = _scan_value(text, pos)
                elif not is_hdr and (bm := BARE_VALUE.match(text, pos)) and JSON_DELIM.match(text, bm.end()): val = ("", bm.end(), "", bm.end())
                else: e = _scan_balanced(text, pos, True); val = ("", e, "", e)
            elif oq in ('"', "'") and not cq:
                j = _scan_balanced(text, pos, until_q=oq)
                nxt, after = (text[j + 1:j + 2], text[j + 2:j + 3]) if j >= 0 else ("", "")
                if j == pos and nxt in " \t\r\n,;}])|&>": continue
                clean = j >= 0 and (nxt in " \t\r\n" or (nxt in ")]}" and after in " \t\r\n)]}|&;"))
                val = ("", j, oq, j + 1) if clean else ("", (e := _scan_balanced(text, j + 1, True) if j >= 0 else n), "", e)
            elif oq or cq or is_hdr: e = _scan_balanced(text, pos, True); val = ("", e, "", e) if e > pos else None
            elif text[pos - 1] in " \t" and (nx := ASSIGN_RE.match(text, pos)) and sec.search(nx.group("key") or nx.group("flag")): continue
            else: val = _scan_value(text, pos)
        if val:
            op, end, cl, pos = val
            out.append(op + (PEM if text[m.end() + len(op):end] == PEM else REDACTED) + cl)
    return "".join(out) + text[pos:]


def redact(text):
    text = TOKEN_RE.sub(REDACTED, BEARER_RE.sub(r"\1 " + REDACTED, _scrub_url(_scrub_pem(text))))
    return EMAIL_RE.sub("<redacted-email>", _scrub_assignments(text))


if __name__ == "__main__":
    sys.stdout.write(redact(sys.stdin.read()))
