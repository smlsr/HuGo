"""CURSOR_SWIMLANE.pdf (+ page-1 PNG) from plan/schedule.json."""
import json, sys, pathlib
sys.path.insert(0, str(pathlib.Path(__file__).parent))
import layout as L
from reportlab.lib.pagesizes import landscape, A3
from reportlab.pdfgen import canvas
from reportlab.pdfbase import pdfmetrics
from reportlab.pdfbase.ttfonts import TTFont
from reportlab.lib import colors
from PIL import Image, ImageDraw, ImageFont
pdfmetrics.registerFont(TTFont("DV", "/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf")); pdfmetrics.registerFont(TTFont("DVB", "/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf"))
PH = {"infra": "#5b8def", "svc": "#39b37a", "ui": "#d99a2b", "verify": "#c15fd0"}
GATES = ["G0-GATE", "G-SEED", "G-API", "G-VERIFY"]

def main():
    s = json.load(open(L.ROOT / "plan" / "schedule.json")); T = s["tickets"]; cap = s["cap"]; span = s["makespanHours"]
    W, H = landscape(A3); c = canvas.Canvas(str(L.ROOT / "plan" / "CURSOR_SWIMLANE.pdf"), pagesize=(W, H))
    x0, y0, rw = 70, H - 70, (H - 140) / cap; sx = (W - x0 - 30) / span
    c.setFont("DVB", 14); c.drawString(30, H - 30, f"HUGO build swimlane — {len(T)} tickets, {cap} agents, continuous merge, makespan {span:.0f} agent-clock hours (critical path {s['criticalPathHours']} h)")
    c.setFont("DV", 8); c.drawString(30, H - 44, "Bar colour = phase (blue infra, green services, amber screens, purple verification). Outlined = critical path. Vertical lines = gates. X axis = hours from start; ticks every 24 h.")
    for a in range(cap):
        y = y0 - (a + 1) * rw; c.setFillColor(colors.HexColor("#f4f5f8" if a % 2 else "#ffffff")); c.rect(x0, y, W - x0 - 30, rw, stroke=0, fill=1)
        c.setFillColor(colors.black); c.setFont("DV", 7); c.drawString(30, y + rw / 2 - 3, f"agent {a + 1}")
    d = 0
    while d <= span:
        x = x0 + d * sx; c.setStrokeColor(colors.HexColor("#c9cdd6")); c.setLineWidth(0.3); c.line(x, y0, x, y0 - cap * rw); c.setFont("DV", 6); c.setFillColor(colors.black); c.drawString(x + 1, y0 + 3, f"D{int(d // 24) + 1}"); d += 24
    for t in T:
        x = x0 + t["start"] * sx; wd = max(1.5, (t["end"] - t["start"]) * sx); y = y0 - t["agent"] * rw + 2
        c.setFillColor(colors.HexColor(PH[t["phase"]])); c.setStrokeColor(colors.black if t["critical"] else colors.HexColor(PH[t["phase"]])); c.setLineWidth(1.1 if t["critical"] else 0.2)
        c.rect(x, y, wd, rw - 4, stroke=1, fill=1); c.setFillColor(colors.white); c.setFont("DV", 4.6)
        if wd > 14: c.drawString(x + 1.5, y + (rw - 4) / 2 - 1.5, t["id"][: int(wd / 2.6)])
    for i, gid in enumerate(GATES):
        g = next(t for t in T if t["id"] == gid); x = x0 + g["end"] * sx
        c.setStrokeColor(colors.red); c.setLineWidth(0.9); c.line(x, y0 + 14 + i * 9, x, y0 - cap * rw); c.setFillColor(colors.red); c.setFont("DVB", 7); c.drawRightString(x - 2, y0 + 14 + i * 9, f"{gid} h+{g['end']:.0f}")
    c.showPage()
    # page 2: spine, gates, levels
    c.setFont("DVB", 14); c.drawString(30, H - 30, "Serial spine (critical path), gates and parallel batches"); c.setFont("DV", 8); y = H - 54
    crit = [t for t in T if t["critical"]]
    c.drawString(30, y, "Critical path: " + " → ".join(t["id"] for t in crit)[:260]); y -= 12; c.drawString(30, y, ("… " + " → ".join(t["id"] for t in crit)[260:520])); y -= 20
    for gid in GATES:
        g = next(t for t in T if t["id"] == gid); c.setFont("DVB", 9); c.drawString(30, y, f"{gid}: starts h+{g['start']:.0f}, done h+{g['end']:.0f}"); y -= 13
    y -= 8; lv = {}
    for t in T: lv.setdefault(t["level"], []).append(t["id"])
    for l in sorted(lv):
        c.setFont("DVB", 8); c.drawString(30, y, f"Level {l} ({len(lv[l])} in parallel)"); c.setFont("DV", 6.5); txt = ", ".join(sorted(lv[l]))
        for k in range(0, len(txt), 250):
            c.drawString(120, y, txt[k:k + 250]); y -= 9
            if y < 40: c.showPage(); y = H - 40
        y -= 4
    c.showPage()
    # page 3+: step table
    def header(title):
        c.setFont("DVB", 12); c.drawString(30, H - 30, title); c.setFont("DVB", 7); c.drawString(30, H - 46, "#"); c.drawString(55, H - 46, "time"); c.drawString(110, H - 46, "merges"); c.drawString(520, H - 46, "starts"); return H - 58
    y = header("Steps: a merge is the trigger")
    for k, st in enumerate(s["steps"], 1):
        c.setFont("DV", 6.2); c.drawString(30, y, str(k)); c.drawString(55, y, f"h+{st['t']:.0f}"); c.drawString(110, y, ", ".join(st["merges"])[:118]); c.drawString(520, y, ", ".join(st["starts"])[:190]); y -= 9
        if y < 36: c.showPage(); y = header("Steps (continued)")
    c.showPage()
    c.setFont("DVB", 12); c.drawString(30, H - 30, "Per agent sequence"); y = H - 50
    for a in range(1, cap + 1):
        seq = " → ".join(t["id"] for t in T if t["agent"] == a); c.setFont("DVB", 7); c.drawString(30, y, f"agent {a}"); c.setFont("DV", 6)
        for k in range(0, len(seq), 290):
            c.drawString(80, y, seq[k:k + 290]); y -= 9
        y -= 3
        if y < 40: c.showPage(); y = H - 40
    c.save()
    # PNG of page 1 drawn with Pillow from the same data
    Wp, Hp = 2400, 1100; im = Image.new("RGB", (Wp, Hp), "white"); d = ImageDraw.Draw(im)
    f = ImageFont.truetype("/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf", 11); fb = ImageFont.truetype("/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf", 20)
    d.text((20, 14), f"HUGO build swimlane — {len(T)} tickets, {cap} agents, makespan {span:.0f} h, critical path {s['criticalPathHours']} h", font=fb, fill="black")
    X0, Y0 = 90, 70; RW = (Hp - 110) / cap; SX = (Wp - X0 - 20) / span
    for a in range(cap):
        d.rectangle([X0, Y0 + a * RW, Wp - 20, Y0 + (a + 1) * RW], fill="#f4f5f8" if a % 2 else "#ffffff"); d.text((14, Y0 + a * RW + RW / 2 - 6), f"agent {a + 1}", font=f, fill="black")
    for t in T:
        x = X0 + t["start"] * SX; wd = max(2, (t["end"] - t["start"]) * SX); y = Y0 + (t["agent"] - 1) * RW + 3
        d.rectangle([x, y, x + wd, y + RW - 6], fill=PH[t["phase"]], outline="black" if t["critical"] else PH[t["phase"]], width=2 if t["critical"] else 1)
        if wd > 60: d.text((x + 3, y + RW / 2 - 9), t["id"][: int(wd / 7)], font=f, fill="white")
    for i, gid in enumerate(GATES):
        g = next(t for t in T if t["id"] == gid); x = X0 + g["end"] * SX; d.line([x, Y0 - 22 + i * 5, x, Hp - 30], fill="red", width=2); d.text((x - 110, 44 + i * 0), "", font=f)
        d.text((max(X0, x - 105), Hp - 40 + (i % 2) * 14), f"{gid} h+{g["end"]:.0f}", font=f, fill="red")
    im.save(L.ROOT / "plan" / "CURSOR_SWIMLANE_p1.png", optimize=True)
    print("swimlane: pdf + png")
if __name__ == "__main__": main()
