#!/usr/bin/env python3
"""Secret and PII scrubber shared by scripts/ready.sh, scripts/ready.d/00-core.sh and
scripts/ready/validate.py (INF-READY; docs/spec/INFRA.md).

`scrub` is idempotent on its own output, so `find_leak` treats any string that `scrub`
would still change as containing an unredacted secret. Keeping redaction and validation
in this one module is what keeps them in lockstep.
"""
from __future__ import annotations

import re

MARKER = "[REDACTED]"

# Matched case-insensitively anywhere inside a key (`apiKey`, `db_password`, `password_hash`,
# `secret_value`, `rsa_jwk`, `HUGO_SESSION_SIGNING_KEY`, `x-bf-vk`).
SECRET_KEY_STEMS = (
    r"password|passwd|secret|token|jwk|credential|auth[_-]?string|"
    r"api[_-]?key|private[_-]?key|signing[_-]?key|virtual[_-]?key|admin[_-]?key|apns[_-]?key|"
    r"kms[_-]?key|database[_-]?url|redis[_-]?url|dsn|[_-]vk|webpush[_-]?vapid[_-]?private|"
    r"companion[_-]?link|signature"
)

# The only part of an Authorization value that survives redaction is one of these scheme
# names; an unknown leading word may itself be credential material.
KNOWN_AUTH_SCHEMES = (
    r"bearer|basic|token|apikey|api-key|digest|aws4-hmac-sha256|goog4-hmac-sha256|negotiate|"
    r"ntlm|hoba|mutual|scram-sha-1|scram-sha-256|vapid|oauth|dpop|gnap|signature|hawk|mac|bot|"
    r"ssws|key|sharedkey|sharedaccesssignature|privatetoken|gssapi|kerberos"
)

# A bare key must start a word; a quoted key may follow anything (`...x"password": ...`).
_KEY_BOUNDARY = r"(?:(?<![A-Za-z0-9_.-])|(?=\\*[\"']))"
_REDACTION = r"\[REDACTED[^\]\s]*\]"
# An unquoted Authorization value runs over every space- or comma-separated credential part
# (including `k="v w"` and JSON-escaped `k=\"v w\"` params) and stops at a quote, brace, pipe,
# the next `Header: ` pair, or a separator before another secret assignment (`, password=x`),
# which the key pass then redacts on its own.
_AUTH_PARAM = r'[A-Za-z0-9_-]+=(?:\\+"[^"]*?\\+"|\\+\'[^\']*?\\+\'|"[^"]*"|\'[^\']*\'|[^\s,"\'{}|\\]+)'
# A plain item runs through any marker an earlier pass put inside it (`[REDACTED_TOKEN].tail`).
_AUTH_ITEM = rf'(?:{_AUTH_PARAM}|[^\s,"\'{{}}|]+)'
_SECRET_ASSIGN = (
    rf"""(?i:\\*["']?[A-Za-z0-9_.-]*?(?:{SECRET_KEY_STEMS}|authorization)[A-Za-z0-9_.-]*\\*["']?[ \t]*[:=])"""
)
_AUTH_UNQUOTED = (
    rf'{_AUTH_ITEM}(?:(?:[ \t]*,[ \t]*|[ \t]+)(?![A-Za-z][A-Za-z0-9_-]*:\s)(?!{_SECRET_ASSIGN}){_AUTH_ITEM})*'
)
_SECRET_ASSIGN_RE = re.compile(_SECRET_ASSIGN)
_SKIP_SEP_RE = re.compile(r"[ \t]*,?[ \t]*")

_PEM_BLOCK_RE = re.compile(
    r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY-----"
)
_PEM_OPEN_RE = re.compile(r"-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----[\s\S]*")
# Userinfo ends at an authority, quote, bracket or whitespace delimiter. `,`, `;` and `&` are legal
# in userinfo (RFC 3986 sub-delims, `redis://:pa;ss&w=rd@db`) and end it only before a secret
# assignment, so `https://a.test","password":"p@ss"` or `https://a.test,password=p@ss` never
# swallows the next key into the URL's marker.
_URI_USERINFO_RE = re.compile(
    r"([A-Za-z][A-Za-z0-9+.-]*://)"
    r"((?:\[REDACTED[^\]\s]*\]|[^/?#\s\"'<>()\[\]{}\\,;&]"
    rf"|[,;&](?![ \t]*[A-Za-z0-9_.-]*?(?:{SECRET_KEY_STEMS}|authorization)[A-Za-z0-9_.-]*[ \t]*[:=]))+)@",
    re.IGNORECASE,
)
_TOKEN_RES = (
    (re.compile(r"\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*"), "[REDACTED_JWT]"),
    (re.compile(r"\b(?:gh[pousr]_[A-Za-z0-9_]{10,}|github_pat_[A-Za-z0-9_]{10,})\b"), "[REDACTED_TOKEN]"),
    (re.compile(r"\bsk-[A-Za-z0-9_-]{16,}\b"), "[REDACTED_TOKEN]"),
    (re.compile(r"\bxox[baprs]-[0-9A-Za-z-]{10,}\b"), "[REDACTED_TOKEN]"),
    (re.compile(r"\bAIza[0-9A-Za-z_-]{20,}\b"), "[REDACTED_KEY]"),
    (re.compile(r"\bAKIA[0-9A-Z]{16}\b"), "[REDACTED_KEY]"),
    (re.compile(r"\bya29\.[A-Za-z0-9._-]+"), "[REDACTED_TOKEN]"),
)
_AUTH_KEY_RE = re.compile(
    _KEY_BOUNDARY
    + r"(?P<kq>\\*[\"']?)(?P<key>[A-Za-z0-9_.-]*?authorization[A-Za-z0-9_.-]*)(?P=kq)[ \t]*[:=][ \t]*",
    re.IGNORECASE,
)
_AUTH_UNQUOTED_RE = re.compile(_AUTH_UNQUOTED)
# What follows `;`, `&`, `|` or `,` inside an unquoted value when it starts the next assignment.
_NEXT_ASSIGN_RE = re.compile(r"\s*\\*[\"']?[A-Za-z_][A-Za-z0-9_.-]*\\*[\"']?\s*[:=]")
_KNOWN_SCHEME_PREFIX_RE = re.compile(rf"(?i)((?:{KNOWN_AUTH_SCHEMES})(?:[ \t]+|\r?\n[ \t]+))\S")
_KNOWN_SCHEME_RE = re.compile(rf"(?i)(?:{KNOWN_AUTH_SCHEMES})")
# A folded (obs-fold) continuation line, and what separates credential parts.
_FOLD_RE = re.compile(r"\r?\n[ \t]+")
_AUTH_SEP_RE = re.compile(r"[ \t]+")
_HEADER_PAIR_RE = re.compile(r"[A-Za-z][A-Za-z0-9_-]*:\s")
_KEY_ASSIGN_RE = re.compile(r"\\*[ \t]*[:=]")
_BARE_BEARER_RE = re.compile(
    rf"(?i)(\bbearer\s+)(?:[A-Za-z0-9._~+/=-]{{8,}}|(?:{_REDACTION})+[A-Za-z0-9._~+/=-][A-Za-z0-9._~+/=\[\]-]*)"
)
_SAS_SCHEME_RE = re.compile(r"(?i)sharedaccesssignature\b")
_KV_KEY_RE = re.compile(
    _KEY_BOUNDARY
    + rf"(?P<kq>\\*[\"']?)(?P<key>[A-Za-z0-9_.-]*?(?:{SECRET_KEY_STEMS})[A-Za-z0-9_.-]*)(?P=kq)[ \t]*[:=][ \t]*",
    re.IGNORECASE,
)
# RFC 7517 private-key members, redacted only in text that carries a JWK (`"kty"`).
_JWK_TEXT_RE = re.compile(r"""\\*["']kty\\*["']|\bkty[ \t]*:""")
_JWK_KEY_RE = re.compile(r"""(?P<kq>\\*["'])(?P<key>d|p|q|dp|dq|qi|k)(?P=kq)[ \t]*:[ \t]*""")
_REDACTION_RE = re.compile(_REDACTION)
_CLOSERS = {"{": "}", "[": "]"}
_EMAIL_RE = re.compile(r"\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b")
_ANSI_RE = re.compile(r"\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)?|[@-Z\\-_])")


def _quote_of(val: str) -> str:
    m = re.match(r"\\*[\"']", val)
    return m.group(0) if m else ""


Token = tuple[int, str]  # (backslash count, quote char) of a possibly escaped quote


def _quote_token(s: str, i: int) -> tuple[Token, int] | None:
    """The quote token starting at `i` (a maximal backslash run then a quote) and its length."""
    j = i
    while j < len(s) and s[j] == "\\":
        j += 1
    if j < len(s) and s[j] in "\"'":
        return (j - i, s[j]), j - i + 1
    return None


def _closes(token: Token, run: int, quote: str) -> bool:
    k, q = token
    if quote != q:
        return False
    # A string opened by a quote behind k backslashes closes on k backslashes plus any number of
    # escaped literal backslashes, each 2*(k+1) long at that depth: an unescaped string (k=0)
    # closes on an even run (`"secret\\"`), a once-escaped one (k=1) on 1, 5, 9, ...
    # (`\"secret\\\\\"`); a deeper `\\\"` (run 3 at k=1) is content, not the closer.
    return run >= k and (run - k) % (2 * (k + 1)) == 0


def _close_token(s: str, i: int, token: Token) -> int:
    """Index just past the token closing a string whose body starts at `i`, or -1."""
    n = len(s)
    while i < n:
        if s[i] == "\\" or s[i] == token[1]:
            j = i
            while j < n and s[j] == "\\":
                j += 1
            if j < n and s[j] in "\"'":
                if _closes(token, j - i, s[j]):
                    return j + 1
                i = j + 1
            else:
                i = max(j, i + 1)
            continue
        i += 1
    return -1


class _QuoteTracker:
    """Left-to-right state of the quoted string (if any) enclosing a position."""

    def __init__(self, s: str) -> None:
        self.s = s
        self.pos = 0
        self.state: Token | None = None

    def at(self, target: int) -> Token | None:
        s = self.s
        while self.pos < target:
            tok = _quote_token(s, self.pos)
            if tok is None:
                self.pos += 1
                continue
            (k, q), length = tok
            end = self.pos + length
            if end > target:
                break
            prev = s[self.pos - 1] if self.pos else " "
            nxt = s[end] if end < len(s) else " "
            if self.state is None:
                # An apostrophe inside a word ("can't") does not open a string.
                if not (q == "'" and k == 0 and prev.isalnum()):
                    self.state = (k, q)
            elif _closes(self.state, k, q):
                if not (q == "'" and k == 0 and nxt.isalnum()):
                    self.state = None
            self.pos = end
        return self.state


def _at_value_boundary(s: str, i: int) -> bool:
    return i >= len(s) or s[i].isspace() or s[i] in ",;&|\\)}]"


def _value_end(s: str, start: int, enclosing: Token | None) -> int:
    """End of the value assigned at `start`.

    A value that opens with a (possibly escaped) quote, `{` or `[` ends where that literal closes
    (when followed by a delimiter). Any other value runs to the next whitespace at nesting depth
    zero, swallowing embedded quoted groups that close before any whitespace, and stops at `,`,
    `;`, `&` or `|` when the next assignment follows (`password=a;api_key="b c"`). No value crosses
    the closing quote of the string it sits in (`enclosing`), so quote boundaries are never
    inverted.
    """
    n = _value_bound(s, start, enclosing)
    literal = start < n and (s[start] in "{[" or _quote_token(s, start) is not None)
    depth: list[str] = []
    i = start
    while i < n:
        # A marker an earlier pass left is an opaque part of the value, never a JSON array, so
        # `secret=[REDACTED_PRIVATE_KEY],tail` still runs to the real boundary.
        marker = _REDACTION_RE.match(s, i) if s[i] == "[" else None
        if marker and marker.end() <= n:
            i = marker.end()
            continue
        tok = _quote_token(s, i)
        if tok is not None:
            (k, q), length = tok
            # At the value start the enclosing quote is the closer only when nothing value-like
            # follows it (`"...password=",`); `password='x'` after a stray apostrophe still opens.
            if enclosing is not None and _closes(enclosing, k, q):
                if i != start or _at_value_boundary(s, i + length):
                    return i
            close = _close_token(s, i + length, (k, q))
            if close == -1 or close > n:
                return n if (i == start or depth) else i
            if not (depth or i == start or not any(ch.isspace() for ch in s[i:close])):
                return i
            i = close
            if not depth and literal and _at_value_boundary(s, i):
                return i
            continue
        c = s[i]
        if c in _CLOSERS:
            depth.append(_CLOSERS[c])
            i += 1
            continue
        if c in "}]":
            if not depth:
                return i
            if c == depth[-1]:
                depth.pop()
            i += 1
            if not depth and literal and _at_value_boundary(s, i):
                return i
            continue
        if c.isspace() and not depth:
            return i
        if c in ",;&|" and not depth and i > start and _NEXT_ASSIGN_RE.match(s, i + 1):
            return i
        i += 1
    return n


def _enclosing_close(s: str, start: int, enclosing: Token | None) -> int:
    """Index of the first quote token at or after `start` that closes `enclosing`, else len(s)."""
    if enclosing is None:
        return len(s)
    i = start
    while i < len(s):
        tok = _quote_token(s, i)
        if tok is None:
            i += 1
            continue
        (k, q), length = tok
        if _closes(enclosing, k, q):
            return i
        i += length
    return len(s)


def _ends_value(s: str, i: int, enclosing: Token | None) -> bool:
    """Whether an unquoted value really ends at `i`: the end, whitespace, a closing bracket, the
    enclosing string's closing quote, or `,`/`;`/`&`/`|` before the next assignment."""
    if i >= len(s) or s[i].isspace() or s[i] in ")}]":
        return True
    tok = _quote_token(s, i)
    if tok is not None:
        return enclosing is not None and _closes(enclosing, *tok[0])
    return s[i] in ",;&|" and _NEXT_ASSIGN_RE.match(s, i + 1) is not None


def _value_bound(s: str, start: int, enclosing: Token | None) -> int:
    """Where a value at `start` must end at the latest: the closing quote of `enclosing`.

    The bound sits before the backslash run of that closer, so a trailing `\\` that escapes it
    stays. A value opening with the enclosing quote itself (`password='x'` after a stray
    apostrophe) means the enclosing state is not trustworthy, so it is not bounded.
    """
    if enclosing is None:
        return len(s)
    tok = _quote_token(s, start)
    if tok is not None and _closes(enclosing, *tok[0]):
        return len(s)
    return _enclosing_close(s, start, enclosing)


def _redacted_value(val: str) -> str:
    if _REDACTION_RE.fullmatch(val):
        return val
    quote = _quote_of(val)
    return f"{quote}{MARKER}{quote}"


def _auth_value(s: str, start: int, enclosing: Token | None) -> tuple[int, str] | None:
    """(end, replacement) for the Authorization value at `start`, or None when there is none."""
    marker = _REDACTION_RE.match(s, start)
    if marker and _ends_value(s, marker.end(), enclosing):
        return marker.end(), marker.group(0)
    if start < len(s) and s[start] in "[{":
        end = _value_end(s, start, enclosing)
        return (end, MARKER) if end > start else None
    n = _value_bound(s, start, enclosing)
    tok = _quote_token(s, start)
    if tok is not None:
        (k, q), length = tok
        if enclosing is not None and _closes(enclosing, k, q) and _at_value_boundary(s, start + length):
            return None
        # A quoted literal closes on the backslash-run parity of its opener; an unclosed one
        # (`"Bearer tok\`), or one closing only past the enclosing string, is redacted to the bound.
        quote = s[start : start + length]
        close = _close_token(s, start + length, (k, q))
        if close > n:
            close = -1
        end = n if close == -1 else close
        inner = s[start + length : n if close == -1 else close - length]
    else:
        quote = ""
        first, end = _auth_unquoted_span(s, start, enclosing)
        if end <= first:
            return None
        inner = s[first:end]
        # `;`, `&` or `|` outside a quoted parameter, before another assignment
        # (`;client_secret=x`), ends the header value; a SharedAccessSignature joins its own
        # `sr=..&sig=..&se=..` parameters with `&`.
        cut_on = ";|" if _SAS_SCHEME_RE.match(inner) else ";&|"
        p = 1
        while p < len(inner):
            tok = _quote_token(inner, p)
            if tok is not None:
                close = _close_token(inner, p + tok[1], tok[0])
                if close == -1:
                    break
                p = close
                continue
            if inner[p] in cut_on and _NEXT_ASSIGN_RE.match(s, first + p + 1):
                inner = inner[:p]
                break
            p += 1
        # A trailing backslash run escapes the enclosing string's closing quote; keep it.
        inner = inner.rstrip("\\")
        # A bare scheme cut off before a secret assignment (`Token token=x`) carries no credential.
        if not inner or (_KNOWN_SCHEME_RE.fullmatch(inner) and _SECRET_ASSIGN_RE.match(s, _skip_sep(s, first + len(inner)))):
            return None
        end = first + len(inner)
        quote = s[start:first]
        scheme = _KNOWN_SCHEME_PREFIX_RE.match(inner)
        kept = scheme.group(1) if scheme else ""
        return end, f"{quote}{kept}{MARKER}"
    scheme = _KNOWN_SCHEME_PREFIX_RE.match(inner)
    kept = scheme.group(1) if scheme else ""
    return end, f"{quote}{kept}{MARKER}{quote}"


def _auth_unquoted_span(s: str, start: int, enclosing: Token | None) -> tuple[int, int]:
    """(first, end) of an unquoted Authorization value: space- or comma-separated credential
    parts, a quoted token after them (`Bearer "tok"`), and a folded continuation line when the
    value so far is empty or only a scheme (`Authorization:\n  Basic x`, `Bearer\n  tok`)."""
    limit = _enclosing_close(s, start, enclosing)
    pos = start
    fold = _FOLD_RE.match(s, pos, limit)
    if fold:
        pos = fold.end()
    first = end = pos
    while pos < limit:
        tok = _quote_token(s, pos) if end > first else None
        if tok is not None:
            (k, q), length = tok
            if enclosing is not None and _closes(enclosing, k, q):
                break
            close = _close_token(s, pos + length, (k, q))
            # A quoted string followed by `:` or `=` is the next key (`... "password": "x"`).
            if close != -1 and _KEY_ASSIGN_RE.match(s, close):
                break
            end = limit if close == -1 or close > limit else close
        else:
            m = _AUTH_UNQUOTED_RE.match(s, pos, limit)
            if not m or not m.group(0):
                break
            end = m.end()
        sep = _AUTH_SEP_RE.match(s, end, limit)
        if sep is None and _KNOWN_SCHEME_RE.fullmatch(s, first, end):
            sep = _FOLD_RE.match(s, end, limit)
        if sep is None or sep.end() >= limit or _HEADER_PAIR_RE.match(s, sep.end()):
            break
        if _SECRET_ASSIGN_RE.match(s, _skip_sep(s, end)):
            break
        nxt = _quote_token(s, sep.end())
        if nxt is None and sep.group(0).startswith((" ", "\t")):
            break
        pos = sep.end()
    return first, end


def _skip_sep(s: str, i: int) -> int:
    """Index after the credential separator (blanks, optionally one comma) at `i`."""
    return _SKIP_SEP_RE.match(s, i).end()


def _kv_value(s: str, start: int, enclosing: Token | None) -> tuple[int, str] | None:
    # An empty value (`password=;token=x`, `password=,`, `password: token=x`) stays empty and the
    # next key is redacted on its own; that next key must be set off by whitespace, because a
    # value written right after the operator (`api_key=my_token==`, `password=key:1`) is the
    # secret itself.
    if start >= len(s) or s[start] in ",;&|":
        return None
    spaced = start > 0 and s[start - 1] in " \t\r\n"
    if spaced and (_KV_KEY_RE.match(s, start) or _AUTH_KEY_RE.match(s, start)):
        return None
    end = _value_end(s, start, enclosing)
    return (end, _redacted_value(s[start:end])) if end > start else None


def _scrub_keys(s: str, key_re: re.Pattern[str], value, skip=None) -> str:
    out: list[str] = []
    pos = 0
    quotes = _QuoteTracker(s)
    while True:
        m = key_re.search(s, pos)
        if not m:
            break
        start = m.end()
        if skip is not None and skip(m):
            out.append(s[pos:start])
            pos = start
            continue
        res = value(s, start, quotes.at(m.start()))
        out.append(s[pos:start])
        if res is None:
            pos = start
            continue
        end, replacement = res
        out.append(replacement)
        pos = end
    out.append(s[pos:])
    return "".join(out)


def _is_authorization_key(m: re.Match[str]) -> bool:
    return "authorization" in m.group("key").lower()


_SCRUB_MAX_PASSES = 8


def scrub(text: str) -> str:
    """Replace secrets in `text` with redaction markers without touching whitespace.

    Passes repeat until nothing changes, because one quote can both close a value and open the
    next key; the result is a fixed point, so `find_leak` never flags an already-scrubbed report.
    A pass only adds markers, so this converges in two or three passes on real input.
    """
    s = text
    for _ in range(_SCRUB_MAX_PASSES):
        nxt = _scrub_once(s)
        if nxt == s:
            break
        s = nxt
    return s


def _scrub_once(text: str) -> str:
    # ANSI sequences go first: `\x1b[31mpassword=` would otherwise hide the key boundary.
    s = _ANSI_RE.sub("", text)
    s = _PEM_BLOCK_RE.sub("[REDACTED_PRIVATE_KEY]", s)
    s = _PEM_OPEN_RE.sub("[REDACTED_PRIVATE_KEY]", s)
    s = _URI_USERINFO_RE.sub(r"\1[REDACTED]@", s)
    # The key passes run before the token and e-mail patterns, so a value is redacted whole
    # rather than cut at a marker those patterns put inside it; markers already present (a PEM,
    # userinfo, or an earlier pass) are opaque parts of a value.
    s = _BARE_BEARER_RE.sub(r"\1[REDACTED]", s)
    s = _scrub_keys(s, _AUTH_KEY_RE, _auth_value)
    s = _BARE_BEARER_RE.sub(r"\1[REDACTED]", s)
    if _JWK_TEXT_RE.search(s):
        s = _scrub_keys(s, _JWK_KEY_RE, _kv_value)
    s = _scrub_keys(s, _KV_KEY_RE, _kv_value, skip=_is_authorization_key)
    for rx, label in _TOKEN_RES:
        s = rx.sub(label, s)
    return _EMAIL_RE.sub("[REDACTED_EMAIL]", s)


def normalize(text: str) -> str:
    s = _ANSI_RE.sub("", str(text))
    s = "".join(ch if ch in ("\n", "\t") or ord(ch) >= 0x20 else " " for ch in s)
    return " ".join(s.split())


def redact(text: object) -> str:
    """Normalize to a single line first, so `scrub` sees exactly what is written to ready.json."""
    if not text:
        return ""
    return scrub(normalize(str(text)))


def find_leak(text: str) -> bool:
    return scrub(text) != text


def truncate_safe(text: str, limit: int = 400) -> str:
    """Truncate already-redacted text to about `limit` characters.

    A `[REDACTED...]` marker is never cut in half and keeps the quote token closing it, and the
    result is a fixed point of `scrub`, so a cut through a scheme name or a quoted value can never
    make `find_leak` flag (or a later pass rewrite) an already-redacted report.
    """
    if len(text) <= limit:
        return text
    cut = text[:limit]
    last_open = cut.rfind("[")
    if last_open != -1 and "]" not in cut[last_open:] and text[last_open:].startswith("[REDACTED"):
        end = text.find("]", last_open)
        if end != -1:
            end += 1
            tok = _quote_token(text, end)
            cut = text[: end + (tok[1] if tok else 0)]
    return scrub(cut)
