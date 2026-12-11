#!/usr/bin/env python3
"""Redact credentials from cloud tool stderr (stdin -> stdout).

Shared by resolve.sh, deploy.sh, data_secrets.sh and cloud_ready.sh. Scrubs Bearer and Basic
credentials, ya29 tokens, JWTs, PEM blocks, URL credentials, key-value and JSON assignments
whose key names a secret (including every key and secret_id in scripts/secrets/manifest.yaml,
and the authorization, cookie and virtual-key headers) and e-mail addresses.
"""
import difflib
import os
import re
import sys

KEY_WORDS = [
    r"password", r"passwd", r"pwd", r"token", r"secret", r"api[_-]?key", r"auth[_-]?string",
    r"private[_-]?key", r"credentials?", r"dsn", r"database[_-]?url", r"redis[_-]?url", r"jwk",
    r"authorization", r"set-cookie", r"cookie", r"x-bf-vk",
]
# Header values ("Basic x", "a=1; b=2") hold spaces and ';', so a bare one runs to the line end.
LINE_KEYS = re.compile(r"authorization|cookie", re.I)
REDACTED = "<redacted-token>"
# A backslash inside a bare value is part of it, unless it escapes a quote that ends the value.
BARE_VALUE = re.compile(r"(?:[^\s,;}\])&'\"\\]|\\[^\s'\"])+")
WORD_CHARS = frozenset("ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_")
# What may follow a quote that closes a string rather than opening a value.
CLOSE_FOLLOW = " \t\r\n,:)}]|&>"
# A word right before a quote that may still open a '...' string: a CLI flag (-H'...') or a
# Python string prefix (b'...').
QUOTE_PREFIX = re.compile(r"-[A-Za-z0-9]+|[bruf]|[brf]{2}", re.I)
QUOTE_BOUNDARY = " \t\r\n([,:=;{"


def manifest_names():
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "secrets", "manifest.yaml")
    names = set()
    try:
        with open(path, encoding="utf-8") as fh:
            for line in fh:
                m = re.match(r"^\s*-?\s*(?:key|env_var|secret_id)\s*:\s*[\"']?([A-Za-z0-9_.-]+)[\"']?\s*$", line)
                if m:
                    names.add(m.group(1))
    except OSError:
        pass
    return sorted(names, key=len, reverse=True)


def scan_value(text, i):
    """Return (opening, end, closing, resume) for the secret value starting at text[i], or None.

    Quoted values may span lines; a quote or bracket left open (truncated output) runs to the
    end of the text, so no part of the secret survives.
    """
    n = len(text)
    if text.startswith(('\\"', "\\'"), i):
        # An escaped-quoted value (JSON inside a string): its closing quote has one backslash
        # in front (a run of 4k+1); 4k+3 escapes a quote inside it, and an even run is an
        # unescaped quote that ends the enclosing string, and with it the value.
        q, j = text[i + 1], i + 2
        while True:
            j = text.find(q, j)
            if j < 0:
                return text[i:i + 2], n, "", n
            run = 0
            while text[j - 1 - run] == "\\":
                run += 1
            if run % 4 == 1:
                return text[i:i + 2], j - 1, text[i:i + 2], j + 1
            if run % 2 == 0:
                return text[i:i + 2], j - run, "", j - run
            j += 1
    c = text[i] if i < n else ""
    if c in ("'", '"'):
        j = i + 1
        while j < n:
            if text[j] == "\\":
                j += 2
            elif text[j] == c:
                return c, j, c, j + 1
            else:
                j += 1
        return c, n, "", n
    if c in ("{", "["):
        # A string inside opens with a quote token (an escaped one too: serialized JSON in raw
        # text) and ends at a quote of its kind at its escape depth or a shallower one; brackets
        # and other quotes inside it are text, and so is an apostrophe inside a word.
        depth, quote, j = 0, None, i
        while j < n:
            ch = text[j]
            if ch == "\\" or ch in ("'", '"'):
                run = 0
                while text[j + run:j + run + 1] == "\\":
                    run += 1
                at = j + run
                x = text[at:at + 1]
                if x not in ("'", '"'):
                    j = at + (run % 2)
                    continue
                key = (x, trailing_ones(run))
                if quote is None:
                    if x == '"' or can_open_single(text, at):
                        quote = key
                elif quote[0] == x and key[1] <= quote[1] and not is_contraction(text, at):
                    quote = None
                j = at + 1
                continue
            if quote is None and ch in ("{", "["):
                depth += 1
            elif quote is None and ch in ("}", "]"):
                depth -= 1
                if depth == 0:
                    return "", j + 1, "", j + 1
            j += 1
        return "", n, "", n
    m = BARE_VALUE.match(text, i)
    return ("", m.end(), "", m.end()) if m else None


def backslashes_before(text, j):
    run = 0
    while j - 1 - run >= 0 and text[j - 1 - run] == "\\":
        run += 1
    return run


def quote_token(text, j):
    """The quote at text[j] with the backslash run that escapes it (none when the run is even)."""
    run = backslashes_before(text, j)
    return "\\" * run + text[j] if run % 2 else text[j]


def closes(text, i, q):
    """Whether a quote q follows text[i]: a ' outside a word, or a " after an even backslash run."""
    j = text.find(q, i)
    while j >= 0:
        escaped = is_contraction(text, j) if q == "'" else backslashes_before(text, j) % 2
        if not escaped:
            return True
        j = text.find(q, j + 1)
    return False


def is_word(ch):
    return ch != "" and ch in WORD_CHARS


def quote_start(text, pos):
    """Where the quote token of the quote at text[pos] starts: its escape depth's backslashes
    in front of it, never the literal backslash pairs before those."""
    return max(0, pos - ((1 << trailing_ones(backslashes_before(text, pos))) - 1))


def quote_prefix(text, q_start):
    """Whether the word right before the quote token at q_start is a CLI flag or a Python
    string prefix (-H'x', b'x') standing alone: at the start, or after a blank or an opening
    or value delimiter, never inside a path or URL (https://x/b'y')."""
    w = q_start
    while is_word(text[w - 1:w]):
        w -= 1
    if text[w - 1:w] == "-" and not is_word(text[w - 2:w - 1]):
        w -= 1
    return (w < q_start and (w == 0 or text[w - 1] in QUOTE_BOUNDARY)
            and QUOTE_PREFIX.fullmatch(text, w, q_start) is not None)


def is_contraction(text, pos):
    """Whether text[pos] is an apostrophe inside a word (don't, or don\'t at any escape depth):
    a word character right before its quote token and right after it, the word not a quote
    prefix (b'SEC'). It is never a quote."""
    q_start = quote_start(text, pos)
    return (text[pos:pos + 1] == "'" and is_word(text[q_start - 1:q_start])
            and is_word(text[pos + 1:pos + 2]) and not quote_prefix(text, q_start))


def can_open_single(text, pos, enclosing=None, span_lines=False):
    """Whether the ' at text[pos] may open a '...' string. After a word it does only when that
    word is a quote prefix (-H'x', b'x'); don't, it's and users' open nothing. A prefixed one
    may hold double quotes (r'"'), but must close on its line (or, for a caller following
    quotes across lines with `span_lines`, outside any "...", stay open: -H'Cookie: a<newline>
    b'), and not at a quote that opens the closed value of a secret assignment ending right
    before it (b'x "api_key": 'SEC'); any other quote after ':' or '=' closes it ('a=1').
    When a "..." at escape depth `enclosing` is open around it, it must also close before any
    double quote or line break that could end that string (msg="failed for b' " api_key="x")."""
    q_start = quote_start(text, pos)
    if not is_word(text[q_start - 1:q_start]):
        return True
    if not quote_prefix(text, q_start):
        return False
    d = trailing_ones(backslashes_before(text, pos))
    k, closed = literal_end(text, pos, d)
    if not closed:
        return span_lines and enclosing is None
    head = text[pos + 1:k - ((1 << d) - 1)]
    # Before ';' opens_value would walk the line through can_open_single again, one level per
    # quote; such a closer closes the string.
    if (head.rstrip(" \t")[-1:] in (":", "=") and assignment_tail(head)
            and literal_end(text, k, d)[1] and text[k + 1:k + 2] != ";"
            and opens_value(text, k, d)):
        return False
    if enclosing is None:
        return True
    for j in range(pos + 1, k):
        if text[j] == '"' and trailing_ones(backslashes_before(text, j)) <= enclosing:
            return False
        if is_escaped_break(text, j, enclosing):
            return False
    return True


def is_escaped_break(text, pos, depth):
    """Whether a line break escaped at an enclosing layer, depth `depth` or shallower, starts
    at text[pos], the start of its backslash run (\\n is one at depth 2 and above); none exists
    at depth 0."""
    run = 0
    while text[pos + run:pos + run + 1] == "\\":
        run += 1
    return (depth > 0 and run > 0 and text[pos - 1:pos] != "\\"
            and text[pos + run:pos + run + 1] in ("n", "r") and (run & -run).bit_length() <= depth)


def trailing_ones(run):
    """The escape depth of a quote after `run` backslashes: decoding that many layers leaves it
    an unescaped quote after an even run of literal backslashes (run >> depth of them)."""
    depth = 0
    while run & 1:
        run >>= 1
        depth += 1
    return depth


def opens_value(text, at, depth):
    """Whether the quote at text[at] (escape depth `depth`) opens a value rather than closing a
    string: a masked literal or any other text follows it, not the end, whitespace, a JSON or
    shell delimiter or an escaped line break. After a ';' it opens one only when it has its own
    closer on the line and every string after that closer on the logical line (up to a line
    break, raw or escaped at its depth, or a shallower quote of its kind) closes there
    ("api_key=";evil"), not when a quote of its kind and depth stays open after that closer and
    not with the quote read as closing a string, so that closer opened the next command's string
    ("; echo "hi"); when another one stays open first, only when the line does not pair up with
    the quote closing a string instead (msg="x token="; cmd "a 'b" k). A quote of the other kind
    shallower than it is text of the string around it."""
    nx = text[at + 1:at + 2]
    if nx == "\x00":
        return True
    if nx == "" or nx in CLOSE_FOLLOW or is_escaped_break(text, at + 1, depth):
        return False
    if nx == ";":
        k, closed = literal_end(text, at, depth)
        if not closed:
            return False
        q = text[at]
        _, first, same = left_open(text, k + 1, depth, q)
        if first is None:
            return True
        _, other, other_same = left_open(text, at + 1, depth, q)
        if first == (q, depth) or same and not other_same:
            return False
        return other is not None
    return True


def left_open(text, j, depth, q):
    """(limit, first, same) for the logical line from text[j] at escape depth `depth`: limit is
    where it ends (a line break, raw or escaped at that depth, or a quote q shallower than
    that), first the first string left open before limit as (quote, escape depth), or None
    when every one closes there, and same whether one of q at `depth` is left open anywhere
    before it. A literal never runs past limit, and after one left open the walk goes on at the
    next character. A quote of the other kind shallower than `depth` is text of the string
    around it, and a ' opens only as can_open_single allows. Each position is decided once per
    text, so the ';' handoffs of one long line stay linear."""
    if _LEFT_OPEN[0] is not text:
        _LEFT_OPEN[:] = [text, {}]
    memo, n, k, path = _LEFT_OPEN[1], len(text), j, []
    while (k, depth, q) not in memo and not (
            k >= n or text[k] in "\r\n" or is_escaped_break(text, k, depth)
            or text[k] == q and not is_contraction(text, k)
            and trailing_ones(backslashes_before(text, k)) < depth):
        path.append(k)
        k += 1
    limit = memo.get((k, depth, q), k)
    for p in path:
        memo[(p, depth, q)] = limit
    enclosing = depth - 1 if depth and q == '"' else None
    path = []
    while j < limit and (j, limit, depth, q) not in memo:
        c, nxt, here = text[j], j + 1, None
        if c in ("'", '"') and not is_contraction(text, j):
            d = trailing_ones(backslashes_before(text, j))
            if d >= depth and (c == '"' or can_open_single(text, j, enclosing)):
                e, ok = literal_end(text, j, d)
                if ok and e < limit:
                    nxt = e + 1
                else:
                    here = (c, d)
        path.append((j, here))
        j = nxt
    first, same = memo.get((j, limit, depth, q), (None, False))
    for p, here in reversed(path):
        if here:
            first, same = here, same or here == (q, depth)
        memo[(p, limit, depth, q)] = (first, same)
    return limit, first, same


def before_assignment(text, i, q_start, at, depth):
    """The end of a header that stops at the quote text[at] (escape depth `depth`), whose token
    starts at q_start: the start of a secret assignment ending right at q_start ("API_KEY=\\"x"),
    when the quote opens that assignment's value, so the header never takes the next secret's
    key with it; otherwise q_start. Literal backslashes before the token stay in the header, and
    a quote that closes the enclosing string opens no value, so a credential right before it
    ("tok=" padding) stays inside the header too."""
    if opens_value(text, at, depth):
        for m in lead_re().finditer(text, i, q_start):
            if m.end() == q_start:
                return m.start()
    return q_start


def masked_end(text, q_start, at, masked):
    """The end of the masked literal opened by the quote token text[q_start:at + 1] (a
    placeholder, then the same token), or None. Text mask_literals left raw holds none."""
    m = PLACEHOLDER.match(text, at + 1) if masked else None
    token = text[q_start:at + 1]
    return m.end() + len(token) if m and text.startswith(token, m.end()) else None


def escaped_header_end(text, i, token, masked=False):
    """End of a header inside an escaped quote token (\\"Authorization: x\\" outside any closed
    string literal). Every enclosing layer quotes with the token's kind and escapes it with
    backslashes; the other kind is never escaped and is only text inside the header. A quote of
    the token's kind at the header's depth (any even run of literal backslashes before its
    token) ends the header just before that token; one at a shallower depth closes an enclosing
    string. A masked literal is passed over whole. Any other double quote, and a single quote
    that may open a string, opens a nested quote that only a quote of its kind and depth closes.
    A line break ends the header when raw, or at a depth up to the header's own outside any
    nested quote or bracket; an apostrophe inside a word is never a quote."""
    n, q = len(text), token[-1]
    h = trailing_ones(len(token) - 1)
    j, depth, inner = i, 0, None
    while j < n:
        ch = text[j]
        if ch in "\r\n":
            return j
        if ch not in ("\\", "'", '"'):
            if inner is None and ch in ("{", "["):
                depth += 1
            elif inner is None and ch in ("}", "]") and depth:
                depth -= 1
            j += 1
            continue
        run = 0
        while j + run < n and text[j + run] == "\\":
            run += 1
        at = j + run
        x = text[at:at + 1]
        if x in ("'", '"'):
            if is_contraction(text, at):
                j = at + 1
                continue
            d = trailing_ones(run)
            q_start = at - ((1 << d) - 1)
            if x == q and d <= h:
                return before_assignment(text, i, q_start, at, d)
            skip = masked_end(text, q_start, at, masked)
            if skip:
                j = skip
                continue
            if inner is None:
                if x == '"' or can_open_single(text, at, h if q == '"' else None):
                    inner = (x, d)
            elif inner == (x, d):
                inner = None
            j = at + 1
            continue
        if x in ("n", "r") and run:
            line = (run & -run).bit_length()
            if line <= h and inner is None and depth == 0:
                return at - (1 << (line - 1))
            j = at + 1
            continue
        j = at
    return n


def outer_end(text, i, at, masked=False):
    """End of a header whose quoted shell argument closes at text[at]: before_assignment's.
    A ' has no escapes, so a backslash before it is the header's own, and when no assignment
    takes the value, text glued to that ' is still the same argument: the header runs over the
    rest of that shell word (-H 'Authorization: x api_key=\\'SEC). The word ends at a blank, a
    shell operator or redirection (;|&<>()), a ] or } closing a bracket of its kind open before
    the header on its line, or a secret assignment with a value of its own (',api_key=SEC',
    'Authorization:Bearer'), keeping the separator before it. A backslash escapes the next
    character (a quote too, which then opens nothing; before a line break it continues the
    word); a masked literal and a quoted segment glued to it are part of it whole. A segment
    that meets a masked literal's quote before its closer is unclosed and ends the word at its
    line end or that quote, whichever is first."""
    end = before_assignment(text, i, at, at, 0)
    if end != at or text[at] != "'":
        return end
    n, j = len(text), at + 1
    ls = max(text.rfind("\n", 0, i), text.rfind("\r", 0, i)) + 1
    before, inside = {"]": 0, "}": 0}, {"]": 0, "}": 0}
    for b in re.compile(r"[\[\]{}]").finditer(text, ls, i):
        c = b.group()
        if c in "[{":
            before["]" if c == "[" else "}"] += 1
        else:
            before[c] = max(0, before[c] - 1)
    while j < n and text[j] not in " \t\r\n;|&<>()":
        c, m = text[j], lead_re().match(text, j)
        if m and has_value(text, m, masked):
            while j > at + 1 and not text[j - 1].isalnum() and text[j - 1] not in "'\"_.-":
                j -= 1
            break
        if c == "\\":
            j = min(n, j + (3 if text.startswith("\r\n", j + 1) else 2))
            continue
        if c in ("'", '"') and text[j - 1] != "\x01":
            k, skip = j + 1, masked_end(text, j, j, masked)
            while not skip and k < n:
                if text[k] in ("'", '"') and masked_end(text, quote_start(text, k), k, masked):
                    break
                if text[k] == c:
                    skip = k + 1
                    break
                k += 2 if c == '"' and text[k] == "\\" else 1
            if not skip:
                eol = re.compile(r"[\r\n]").search(text, j)
                return min(eol.start() if eol else n, k)
            j = skip
            continue
        if c in "]}" and not inside[c] and before[c]:
            break
        if c in "[{":
            inside["]" if c == "[" else "}"] += 1
        elif c in "]}":
            inside[c] = max(0, inside[c] - 1)
        j += 1
    return j if j > at + 1 else at


def header_end(text, i, outer, masked=False):
    """End of a header value starting at text[i]. Inside the `outer` quote of a quoted shell
    argument (-H 'Cookie: ...'), its first unescaped occurrence ends the header whatever is
    still open (in '...' a backslash escapes nothing), and leaves a secret assignment right
    before it whose value follows to that assignment; an escaped outer quote is left to
    escaped_header_end, and an outer quote that never closes bounds nothing. Otherwise the
    header ends at the newline after every quoted string and bracket it opened has closed, so a
    multiline secret inside it ("Cookie: secret=\"a<newline>b\"") is covered. An unclosed one
    runs to the end."""
    if len(outer) > 1:
        return escaped_header_end(text, i, outer, masked)
    if outer and not closes(text, i, outer):
        outer = ""
    n, depth, j = len(text), 0, i
    while j < n:
        ch = text[j]
        if ch == "\\":
            if outer == "'" and text[j + 1:j + 2] == "'":
                return outer_end(text, i, j + 1, masked)
            j += 2
            continue
        if outer and ch == outer and not is_contraction(text, j):
            return outer_end(text, i, j, masked)
        if ch in ("'", '"') and (j == i or text[j - 1] in " \t\r\n=:,;([{"):
            k = j + 1
            while k < n and (text[k] != ch or is_contraction(text, k)):
                if outer and text[k] == outer and not is_contraction(text, k):
                    return outer_end(text, i, k, masked)
                if text[k] == "\\":
                    if outer == "'" and text[k + 1:k + 2] == "'":
                        return outer_end(text, i, k + 1, masked)
                    k += 2
                else:
                    k += 1
            if k >= n:
                return n
            j = k + 1
            continue
        if ch in ("{", "["):
            depth += 1
        elif ch in ("}", "]") and depth:
            depth -= 1
        elif ch == "\n" and depth == 0 and not outer:
            return j
        j += 1
    return n



# A JSON literal after a quoted key that stays: empty, null, true or false before a delimiter.
JSON_KEEP = ("", "null", "true", "false")
JSON_DELIM = re.compile(r"""[ \t]*(?:[,}\]\r\n"']|\\["']|$)""")
LITERAL_DEPTH = 8
KEY_FOLLOWS = re.compile(r"[ \t]*[:=]")
KEY_IDENT = re.compile(r"[A-Za-z0-9_.-]+")
HEX4 = re.compile(r"[0-9a-fA-F]{4}")
PLACEHOLDER = re.compile("\x00(\\d+)\x01")
PEM_BLOCK = re.compile(r"-----BEGIN ([A-Z0-9 ]+)-----[\s\S]*?-----END \1-----")
PEM_MARK = re.compile(r"-----(BEGIN|END) ([A-Z0-9 ]+)-----")
OPEN_PEM = re.compile(r"-----BEGIN [A-Z0-9 ]+-----[\s\S]*")
PEM = "<redacted-pem>"
_LEAD = []
_OPEN_SCAN = [None, False, 0, [], 0, []]
_LEFT_OPEN = [None, {}]


def lead_re():
    if not _LEAD:
        words = KEY_WORDS + [re.escape(n) for n in manifest_names()]
        key = r"(?<![A-Za-z0-9_.-])[A-Za-z0-9_.-]*(?:" + "|".join(words) + r")[A-Za-z0-9_.-]*"
        quote = r"(?:\\?['\"])?"
        _LEAD.append((re.compile(r"(?P<key>" + quote + key + quote + r")\s*[:=][ \t]*", re.I),
                      quote + key + quote + r"\s*[:=]"))
    return _LEAD[0][0]


def decode_literal(content, quote='"'):
    """One escape layer of a string literal quoted with `quote`: the decoded text, and for each
    decoded character the source it came from. A \\u surrogate pair is one character; \\' is
    an escape only in a '...' layer, and unknown escapes stay as written."""
    simple = {'"': '"', "\\": "\\", "/": "/", "n": "\n", "r": "\r", "t": "\t", "b": "\b", "f": "\f"}
    if quote == "'":
        simple["'"] = "'"
    chars, src, i, n = [], [], 0, len(content)
    while i < n:
        c = content[i]
        if c == "\\" and i + 1 < n:
            nx = content[i + 1]
            if nx in simple:
                chars.append(simple[nx]); src.append(content[i:i + 2]); i += 2
                continue
            if nx == "u" and HEX4.fullmatch(content, i + 2, i + 6):
                cp, size = int(content[i + 2:i + 6], 16), 6
                if (0xD800 <= cp < 0xDC00 and content.startswith("\\u", i + 6)
                        and HEX4.fullmatch(content, i + 8, i + 12)
                        and 0xDC00 <= int(content[i + 8:i + 12], 16) < 0xE000):
                    cp = 0x10000 + ((cp - 0xD800) << 10) + int(content[i + 8:i + 12], 16) - 0xDC00
                    size = 12
                chars.append(chr(cp)); src.append(content[i:i + size]); i += size
                continue
        chars.append(c); src.append(c); i += 1
    return "".join(chars), src


def encode_literal(text, quote='"'):
    """The escape layer of a literal quoted with `quote` for text; control characters and lone
    surrogates stay escaped, so the output always encodes."""
    out = []
    for c in text:
        if c in (quote, "\\"):
            out.append("\\" + c)
        elif c in "\n\r\t":
            out.append({"\n": "\\n", "\r": "\\r", "\t": "\\t"}[c])
        elif ord(c) < 0x20 or 0xD800 <= ord(c) <= 0xDFFF:
            out.append("\\u%04x" % ord(c))
        else:
            out.append(c)
    return "".join(out)


def redact_literal(content, depth, layers=1, quote='"'):
    """Redact the inside of a literal quoted with `quote` at its own escape layer (`layers`
    down, for an escaped literal in raw text) and write it back: the characters redaction kept
    keep their original spelling, so only secrets change."""
    decoded, src = decode_literal(content, quote)
    if layers > 1:
        red = redact_literal(decoded, depth, layers - 1, quote)
    else:
        red = redact_layer(decoded, depth + 1)
    if red == decoded:
        return content
    if len(decoded) > 20000:
        return encode_literal(red, quote)
    out = []
    for tag, i1, i2, j1, j2 in difflib.SequenceMatcher(None, decoded, red, autojunk=False).get_opcodes():
        out.append("".join(src[i1:i2]) if tag == "equal" else encode_literal(red[j1:j2], quote))
    return "".join(out)


def assignment_tail(text):
    """The secret assignment that ends text ("x api_key="), or None."""
    for m in lead_re().finditer(text):
        if m.end() == len(text):
            return m
    return None


def literal_end(text, i, h):
    """(k, closed) for the literal opened by the quote at text[i] at escape depth h. A "..."
    literal ends at its next unescaped " on the line; a backslash before a line break escapes
    nothing, so an unclosed one stops at the line end (k). A '...' shell string has no escape
    layer and ends at its next unescaped ' on the line; a \\' inside it is a deeper quote token
    ('{\\'k\\': 1}' in a Python repr). An escaped literal (\\"...\\" in raw text) ends at a quote
    of its kind at its depth, after any even run of literal backslashes; a deeper one is text,
    and a quote of a shallower depth, or a line break escaped at its depth or a shallower one,
    ends the enclosing string first, so the literal is unclosed. An apostrophe inside a word is
    never a quote."""
    n, q, k = len(text), text[i], i + 1
    while k < n and text[k] not in "\r\n":
        c = text[k]
        if c == "\\" and h:
            run = 0
            while text[k + run:k + run + 1] == "\\":
                run += 1
            if text[k + run:k + run + 1] in ("n", "r") and (run & -run).bit_length() <= h:
                return k, False
            k += run
            continue
        if c == "\\" and q == '"':
            k += 2 if k + 1 < n and text[k + 1] not in "\r\n" else 1
            continue
        if c == q and not is_contraction(text, k):
            d = trailing_ones(backslashes_before(text, k))
            if d < h:
                return k, False
            if d == h:
                return k, True
        k += 1
    return k, False


def redact_quoted(content, depth, layers, quote):
    return redact_literal(content, depth, layers, quote) if layers else redact_layer(content, depth + 1)


def decode_spans(content, layers, quote='"'):
    """content decoded `layers` escape layers down, and for each decoded character the
    (start, end) span of content it came from."""
    spans = [(c, c + 1) for c in range(len(content))]
    for _ in range(layers):
        content, src = decode_literal(content, quote)
        merged, pos = [], 0
        for s in src:
            merged.append((spans[pos][0], spans[pos + len(s) - 1][1]))
            pos += len(s)
        spans = merged
    return content, spans


def normalize_key(content, decoded, spans, start, end):
    """content with the key name in decoded[start:end] written as its decoded identifier
    ("api\\u005fkey" becomes "api_key"); every other character stays as written, so no quote
    or control character is ever unescaped."""
    s, e = KEY_IDENT.search(decoded, start, end).span()
    return content[:spans[s][0]] + decoded[s:e] + content[spans[e - 1][1]:]


def mask_literals(text, depth):
    r"""Replace every closed string literal ("..." or a '...' shell string) with a placeholder
    ("\x00N\x01") between its own quotes, and return the masked text, each literal redacted at
    its own layer, and each literal decoded. A "..." literal is decoded one escape layer down
    and a '...' one none (it has no escape layer); an escaped literal (\"...\" in raw text) one
    more per escape depth, each layer escaping its own quote kind (\'...\' in a Python repr
    unescapes \' and \\). Nothing outside a literal pairs with a quote inside it or runs past
    it, and an unclosed quote is passed over alone. A ' after a word opens a literal only as
    can_open_single allows (b'x', -H'Cookie: x').
    A key (a literal before ':' or '=') stays as written unless redacting it changed it, or
    its decoded spelling is a bare identifier naming a secret ("api\u005fkey"), which replaces
    it. A literal ending in a bare secret assignment whose closing quote opens the value
    ("Cookie\": "a=1") is that assignment's prefix: it stays, its key decoded the same way,
    and scanning resumes at that quote."""
    if depth >= LITERAL_DEPTH or "\x00" in text or "\x01" in text:
        return text, [], []
    out, lits, decs, i, n, last = [], [], [], 0, len(text), 0

    def mask(start, end, red, dec):
        out.append(text[last:start + 1] + "\x00%d\x01" % len(lits))
        lits.append(red)
        decs.append(dec)
        return end

    while i < n:
        q = text[i]
        if q not in ('"', "'"):
            i += 1
            continue
        run = backslashes_before(text, i)
        h = trailing_ones(run)
        k, closed = literal_end(text, i, h)
        if not closed or (q == "'" and not can_open_single(text, i)):
            i += 1
            continue
        close = k - ((1 << h) - 1)
        content = text[i + 1:close]
        layers = h + (q == '"')
        decoded, spans = decode_spans(content, layers, q)
        if KEY_FOLLOWS.match(text, k + 1):
            red = redact_quoted(content, depth, layers, q)
            if red != content:
                last = mask(i, close, red, decoded)
            elif (decoded != content and KEY_IDENT.fullmatch(decoded)
                  and lead_re().fullmatch(decoded + ":")):
                out.append(text[last:i + 1] + decoded)
                last = close
            i = k + 1
            continue
        tail = assignment_tail(decoded)
        if tail and opens_value(text, k, h):
            key = normalize_key(content, decoded, spans, tail.start("key"), tail.end("key"))
            out.append(text[last:i + 1] + key)
            last = i = close
            continue
        last = mask(i, close, redact_quoted(content, depth, layers, q), decoded)
        i = k + 1
    out.append(text[last:])
    return "".join(out), lits, decs


def pem_end_cut(lit, dec, end, at):
    """Where the END line that ends at dec[at] ends in lit (the literal as redacted at its own
    layer), or None when lit spells or redacts its END lines differently than dec has them."""
    found = [m.end() for m in re.finditer(re.escape(end), lit)]
    return found[dec.count(end, 0, at) - 1] if len(found) == dec.count(end) else None


def join_pem_chunks(lits, decs):
    """A PEM block split across string literals ("-----BEGIN X-----\\n" "MII..." "-----END
    X-----"): every literal after the one it opens in, up to the one holding its END line, is
    part of it, and so is every block that opens in those literals. One scan in order pairs
    each END with the latest open BEGIN of its label, once; the last literal keeps what follows
    its END lines, and the first is whole when its BEGIN sits in a block closed within it. A
    BEGIN that no later literal closes stays confined to its own literal."""
    opened, pairs = {}, []
    for c, dec in enumerate(decs):
        for m in PEM_MARK.finditer(dec):
            stack = opened.setdefault(m.group(2), [])
            if m.group(1) == "BEGIN":
                stack.append((c, m.start()))
            elif stack:
                a, s = stack.pop()
                if a < c:
                    pairs.append((a, c, s, m.group(2), m.end()))
    pairs.sort(reverse=True)
    while pairs:
        group = [pairs.pop()]
        a, b = group[0][:2]
        while pairs and pairs[-1][0] < b:
            group.append(pairs.pop())
            b = max(b, group[-1][1])
        if any(start == a and any(m.start() <= s < m.end() for m in PEM_BLOCK.finditer(decs[a]))
               for start, _, s, _, _ in group):
            lits[a] = PEM
        for c in range(a + 1, b):
            lits[c] = PEM
        cuts = [pem_end_cut(lits[b], decs[b], "-----END %s-----" % label, e)
                for _, c, _, label, e in group if c == b]
        lits[b] = PEM + (lits[b][max(cuts):] if None not in cuts else "")


def has_value(text, m, masked=False, limit=None):
    """Whether the secret assignment m has a value of its own right after it, before `limit`:
    never Base64 padding ("SECRETPASS==") or a shell operator after '=', nor a quote that
    closes a string open around it, nor a quoted key ("next": ...). A header line takes the
    rest of its line or quote; any other key the value scan_value finds there."""
    bound, p = len(text) if limit is None else limit, m.end()
    e = p
    while text[p - 1] == "=" and e < bound and text[e] == "=":
        e += 1
    at = e
    while at < bound and text[at] == "\\":
        at += 1
    line_key = LINE_KEYS.search(m.group("key"))
    pipe_ends = line_key or m.group(0).rstrip(" \t").endswith("=")
    if e >= bound or text[e] in " \t\r\n,;}])&" or text[e] == "|" and pipe_ends:
        return False
    if at < bound and text[at] in ("'", '"'):
        q_start, d = quote_start(text, at), trailing_ones(backslashes_before(text, at))
        skip = masked_end(text, q_start, at, masked)
        if not skip:
            if closing_quote(open_quotes(text, at, masked), text[at], d) is not None:
                return False
            k, closed = literal_end(text, at, d)
            skip = closed and k + 1
        return not (skip and KEY_FOLLOWS.match(text, skip))
    if line_key:
        stack = open_quotes(text, e, masked)
        return not is_escaped_break(text, e, stack[-1][1] if stack else 0)
    # Whether scan_value finds a value at all depends on its first two characters only.
    return scan_value(text[p:min(bound, p + 2)], 0) is not None


def json_scalar_end(text, i, masked=False):
    """End of an unquoted value after a quoted key: the first unescaped JSON delimiter, line
    break or unmasked quote closing an enclosing string ("..." always, ' only when a '...' is
    open around the value; any other ' is text), trailing blanks left out. A masked literal
    inside the value is part of it whole, unless it is the next key after a blank. An embedded
    secret assignment after a blank, ';' or '&' with a value of its own ends the value where it
    starts, so it is redacted as its own assignment; a value that is itself an assignment, or
    ends in one ("my_token=" padding), stays whole."""
    n, j, single = len(text), i, None
    while j < n:
        c = text[j]
        if c in ",}]\r\n":
            break
        if c != "\\" and c not in ("'", '"'):
            j += 1
            continue
        run = 0
        while text[j + run:j + run + 1] == "\\":
            run += 1
        at = j + run
        x = text[at:at + 1]
        if x not in ("'", '"'):
            j = at + (run % 2 and x not in ("", "\r", "\n"))
            continue
        if is_contraction(text, at):
            j = at + 1
            continue
        q_start = at - ((1 << trailing_ones(run)) - 1)
        close = masked_end(text, q_start, at, masked)
        if not close:
            if x == "'" and single is None:
                # No quote between i and q_start opened or closed one, so this is the state at i.
                single = any(q == "'" for q, _ in open_quotes(text, q_start, masked))
            if x == "'" and not single:
                j = at + 1
                continue
            j = q_start
            break
        if text[q_start - 1:q_start] in (" ", "\t") and KEY_FOLLOWS.match(text, close):
            j = q_start
            break
        j = close
    end = j
    for m in lead_re().finditer(text, i, end):
        # Only an assignment ending at the quote the value stopped at may look at that quote:
        # one that opens a string (neither closing one nor a key) holds its value ("SEC\nb").
        bound = None if m.end() == end else end
        if m.start() > i and text[m.start() - 1] in " \t;&" and has_value(text, m, masked, bound):
            end = m.start()
            break
    while end > i and text[end - 1] in " \t":
        end -= 1
    return end


def redact_assignments(text, masked=False):
    lead = lead_re()
    out, pos = [], 0
    while True:
        m = lead.search(text, pos)
        if not m:
            out.append(text[pos:])
            break
        out.append(text[pos:m.end()])
        pos = start = m.end()
        k = m.group("key")
        line_key = LINE_KEYS.search(k)
        # "password: api_token=x": a spaced empty value followed by the next secret assignment
        # with a value of its own leaves that assignment to the next pass; one with none is the
        # value ("password=api_token==", "secret": abc_token=,, api_key = SECRETPASS==). A
        # header ("Cookie: token=a; session=b") is one value to the end of its line or quote.
        nxt = lead.match(text, pos)
        if not line_key and text[m.end() - 1] in " \t" and nxt and has_value(text, nxt, masked):
            continue
        # The key's quote tokens, escape depth included (\"authorization\" in serialized JSON).
        # One closed by the same token is a structured key; one only opened is a quoted header
        # argument whose quote ends it; a mismatched pair is a bare header line.
        ks, ke = m.start("key"), m.end("key")
        qs = ks + 1 if text[ks] == "\\" else ks
        open_q = quote_token(text, qs) if text[qs] in ("'", '"') else ""
        close_q = quote_token(text, ke - 1) if ke - 1 > qs and text[ke - 1] in ("'", '"') else ""
        if open_q and close_q == open_q:
            # A structured key owns exactly its quoted or bracketed JSON value. An unquoted
            # one runs to the next JSON delimiter or embedded secret assignment (null, true and
            # false before a delimiter stay), or for a header to the end of its line.
            c = text[pos:pos + 1]
            if c in ("'", '"', "{", "[") or text.startswith(('\\"', "\\'"), pos):
                opening, end, closing, pos = scan_value(text, pos)
                out.append(opening + REDACTED + closing)
                continue
            bare = BARE_VALUE.match(text, pos)
            bare_end = bare.end() if bare else pos
            if text[pos:bare_end] in JSON_KEEP and JSON_DELIM.match(text, bare_end):
                continue
            end = header_end(text, start, "", masked) if line_key else json_scalar_end(text, pos, masked)
            if end > pos:
                out.append(REDACTED)
                pos = end
            continue
        value = scan_value(text, pos)
        if value is None:
            continue
        opening, end, closing, pos = value
        outer = open_q if line_key and not close_q else ""
        if outer:
            # -H "Authorization: Basic x": the quote that opened the header argument also
            # closes it, whatever quoting the value scan saw inside.
            opening = closing = ""
            pos = header_end(text, start, outer, masked)
        elif line_key and text[pos - 1:pos] not in ("}", "]"):
            # A header line owns everything up to its end, an unmatched quote included.
            pos = max(pos, header_end(text, start, "", masked))
        out.append(opening + REDACTED + closing)
    return "".join(out)


def closing_quote(stack, c, d):
    """Where in an open_quotes stack (outermost first) the quote c at escape depth d closes, or
    None: the outermost open quote of its kind it reaches from the innermost out at its depth
    or a deeper one, with every quote opened inside, stopping at the first of its depth. Only a
    "..." shallower than it stops the search, since the quote is escaped text of that string;
    any other open quote (deeper, or of the other kind, left unclosed inside) ends with it."""
    close = None
    for k in range(len(stack) - 1, -1, -1):
        qc, qd = stack[k]
        if qc == c and d <= qd:
            close = k
            if d == qd:
                break
        elif qc == '"' and qd < d:
            break
    return close


def open_quotes(text, end, masked=False):
    """The quotes still open at text[end], outermost first, as (quote, escape depth). A quote
    closes the open ones closing_quote finds; otherwise it opens one, a ' only as
    can_open_single allows inside the innermost open "..." (outside any, a prefixed one may
    span lines). Masked literals and apostrophes inside words are passed over."""
    # redact_assignments asks about one text at rising offsets: resuming the last scan of the
    # same text, or where it started when asked about an offset before its end, keeps a value
    # per line linear rather than quadratic.
    last, was_masked, j, stack, j0, stack0 = _OPEN_SCAN
    if last is not text or was_masked != masked:
        j, stack, j0, stack0 = 0, [], 0, []
    elif j > end:
        j, stack = (j0, stack0) if j0 <= end else (0, [])
    j0, stack0 = j, list(stack)
    stack = list(stack)
    while j < end:
        c = text[j]
        if c not in ("'", '"') or is_contraction(text, j):
            j += 1
            continue
        d, q_start = trailing_ones(backslashes_before(text, j)), quote_start(text, j)
        skip = masked_end(text, q_start, j, masked)
        if skip:
            j = skip
            continue
        close = closing_quote(stack, c, d)
        if close is not None:
            del stack[close:]
        else:
            enclosing = next((e for q, e in reversed(stack) if q == '"'), None)
            if c == '"' or can_open_single(text, j, enclosing, True):
                stack.append((c, d))
        j += 1
    _OPEN_SCAN[:] = [text, masked, j, list(stack), j0, stack0]
    return stack


def open_quote_closer(text, start, masked=False):
    """The quote tokens after text[start] that close the quotes left open before start (a
    multiline "Authorization: a<newline>b..." running into a PEM block), innermost first, each
    only when it closes; "" when none does. open_quotes itself follows every quote of the tail,
    so one opened and closed after start pairs with its own, and a quote that closes several
    open ones at once is kept once."""
    live, out, k, n = len(open_quotes(text, start, masked)), [], start, len(text)
    while live and k < n:
        if text[k] in ("'", '"') and not is_contraction(text, k):
            # open_quotes resumes its last scan, so stepping one quote at a time stays linear.
            left = len(open_quotes(text, k + 1, masked))
            if left < live:
                out.append(text[quote_start(text, k):k + 1])
                live = left
        k += 1
    return "".join(out)


def redact_layer(text, depth):
    # String literals (JSON values, JSON inside JSON, shell strings) are redacted at their own
    # layer first and stand in as opaque placeholders here, so no pattern below crosses,
    # re-pairs or splits their quotes and escapes. A PEM block in this layer's text takes the
    # literals inside it (a quoted header attribute) along; an unclosed one runs to the end
    # before any other pattern, keeping only the closer of a quote still open before it.
    text, lits, decs = mask_literals(text, depth)
    masked = bool(lits)
    join_pem_chunks(lits, decs)
    text = PEM_BLOCK.sub(PEM, text)
    pem = OPEN_PEM.search(text)
    if pem:
        text = text[:pem.start()] + PEM + open_quote_closer(text, pem.start(), masked)
    text = re.sub(r"(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+", "Bearer <redacted-token>", text)
    text = re.sub(r"(?i)\bBasic\s+[A-Za-z0-9._~+/=-]+", "Basic <redacted-token>", text)
    text = re.sub(r"\bya29\.[A-Za-z0-9._-]+", "<redacted-token>", text)
    text = re.sub(r"\beyJ[A-Za-z0-9_-]+\.eyJ[A-Za-z0-9_-]+\.[A-Za-z0-9_-]*", "<redacted-token>", text)
    lead_re()
    assignment = _LEAD[0][1]
    # URL userinfo runs to the last '@' of the authority, so an '@' or '&' inside a password is
    # covered; ',', ';' and '&' end it only where another secret assignment starts. This runs
    # before the assignments, whose bare values stop at '&'.
    text = re.sub(
        r"://(?:[^/?#\s'\"<>\[\]{}()\\,;&\x00\x01]|[,;&](?!\s*" + assignment + r"))*@",
        "://<redacted-credentials>@", text, flags=re.I)
    text = redact_assignments(text, masked)
    if lits:
        text = PLACEHOLDER.sub(lambda m: lits[int(m.group(1))], text)
        text = re.sub("\x00\\d*|\x01", "", text)
    return text


def redact(text):
    text = redact_layer(text, 0)
    text = re.sub(r"\b[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}\b", "<redacted-email>", text)
    return text


if __name__ == "__main__":
    sys.stdout.write(redact(sys.stdin.read()))
