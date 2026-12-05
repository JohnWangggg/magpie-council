#!/usr/bin/env python3
"""Render the 0.2.17 launch demo as a terminal-style GIF and MP4.

No screen recording: frames are drawn with PIL from a scripted (but real-looking)
session, so the output is deterministic and reviewable in the repo.
"""
from __future__ import annotations

import os
import shutil
import subprocess
import tempfile
from pathlib import Path

from PIL import Image, ImageDraw, ImageFont

W, H = 1080, 640
FPS = 8
FRAME_MS = 1000 // FPS
OUT_DIR = Path(__file__).resolve().parent / "assets"
FONT_PATH = "/System/Library/Fonts/Menlo.ttc"

BG = (8, 11, 18)
CARD = (15, 19, 28)
CARD_EDGE = (39, 47, 65)
TEXT = (226, 232, 240)
MUTED = (139, 149, 175)
ACCENT = (122, 162, 255)
GREEN = (52, 211, 153)
AMBER = (251, 191, 36)
RED = (248, 113, 113)
MAGENTA = (196, 145, 255)
PROMPT = (56, 189, 248)

try:
    FONT = ImageFont.truetype(FONT_PATH, 17)
    FONT_BOLD = ImageFont.truetype(FONT_PATH, 17, index=1)
    FONT_SMALL = ImageFont.truetype(FONT_PATH, 14)
    FONT_TITLE = ImageFont.truetype(FONT_PATH, 34, index=1)
    FONT_SUB = ImageFont.truetype(FONT_PATH, 20)
except Exception:
    FONT = ImageFont.load_default()
    FONT_BOLD = FONT
    FONT_SMALL = FONT
    FONT_TITLE = FONT
    FONT_SUB = FONT

WRAP = 64
LINE_H = 25
TOP = 86
LEFT = 42


def wrap(text: str, width: int = WRAP) -> list[str]:
    if not text:
        return [""]
    if text.startswith("|") or len(text) <= width:
        return [text]
    words = text.split(" ")
    out, cur = [], ""
    for word in words:
        candidate = word if not cur else cur + " " + word
        if len(candidate) > width and cur:
            out.append(cur)
            cur = "  " + word
        else:
            cur = candidate
    if cur:
        out.append(cur)
    return out


def rich_segments(text: str) -> list[tuple[str, bool]]:
    parts = text.split("**")
    return [(part, i % 2 == 1) for i, part in enumerate(parts) if part != ""]


def draw_rich(draw: ImageDraw.ImageDraw, x: int, y: int, text: str, color: tuple[int, int, int]) -> int:
    for part, bold in rich_segments(text):
        font = FONT_BOLD if bold else FONT
        draw.text((x, y), part, font=font, fill=color)
        x += int(draw.textlength(part, font=font))
    return x


def rich_width(draw: ImageDraw.ImageDraw, text: str) -> int:
    total = 0
    for part, bold in rich_segments(text):
        total += int(draw.textlength(part, font=FONT_BOLD if bold else FONT))
    return total


def color_for(line: str) -> tuple[int, int, int]:
    stripped = line.lstrip()
    if stripped.startswith("$"):
        return TEXT
    if stripped.startswith("[progress") or stripped.startswith("[council"):
        return MUTED
    if stripped.startswith("###"):
        return ACCENT
    if stripped.startswith("[ok]"):
        return GREEN
    if stripped.startswith("[MISS]"):
        return AMBER
    if stripped.startswith("##"):
        return MAGENTA
    if stripped.startswith("|") or stripped.startswith("wrote "):
        return (203, 213, 225)
    if stripped.startswith("- **C"):
        return TEXT
    if stripped.startswith("- Judge") or stripped.startswith("- Operator"):
        return (203, 213, 225)
    return TEXT


class Timeline:
    def __init__(self) -> None:
        self.lines: list[str] = []
        self.status = "magpie-council — auditable council"
        self.frames: list[Image.Image] = []

    def render(self) -> Image.Image:
        img = Image.new("RGB", (W, H), BG)
        draw = ImageDraw.Draw(img)
        # terminal card
        draw.rounded_rectangle((18, 18, W - 18, H - 18), radius=16, fill=CARD, outline=CARD_EDGE, width=1)
        draw.rounded_rectangle((18, 18, W - 18, 56), radius=16, fill=(20, 25, 36), outline=CARD_EDGE, width=1)
        draw.rectangle((18, 44, W - 18, 56), fill=(20, 25, 36))
        for i, c in enumerate([(255, 95, 86), (255, 189, 46), (39, 201, 63)]):
            draw.ellipse((38 + i * 22, 31, 48 + i * 22, 41), fill=c)
        draw.text((110, 29), self.status, font=FONT_SMALL, fill=MUTED)

        # visible lines (tail)
        max_lines = (H - TOP - 28) // LINE_H
        visible = self.lines[-max_lines:]
        y = TOP
        for line in visible:
            if line.startswith("$ "):
                draw.text((LEFT, y), "$", font=FONT_BOLD, fill=PROMPT)
                draw_rich(draw, LEFT + 16, y, line[2:], TEXT)
            elif line.startswith("|"):
                draw.text((LEFT, y), line, font=FONT_SMALL, fill=color_for(line))
            else:
                draw_rich(draw, LEFT, y, line, color_for(line))
            y += LINE_H

        # cursor
        if self.lines and not self.lines[-1].startswith("#TITLE#"):
            last = self.lines[-1]
            width = rich_width(draw, last)
            if last.startswith("$ "):
                width = 16 + rich_width(draw, last[2:])
            draw.rectangle((LEFT + width + 3, y - LINE_H + 3, LEFT + width + 11, y - 3), fill=ACCENT)
        return img

    def snap(self, repeat: int = 1) -> None:
        img = self.render()
        for _ in range(repeat):
            self.frames.append(img.copy())

    def pause(self, seconds: float) -> None:
        self.snap(max(1, int(seconds * FPS)))

    def add_line(self, text: str, reveal: str = "instant", cps: int = 24, hold: float = 0.08) -> None:
        for part in wrap(text):
            if reveal == "type":
                self.lines.append(part[:0])
                step = max(1, cps // FPS)
                for i in range(0, len(part), step):
                    self.lines[-1] = part[: i + step]
                    self.snap()
                self.lines[-1] = part
            else:
                self.lines.append(part)
                self.snap()
            self.pause(hold)

    def blank(self, seconds: float = 0.15) -> None:
        self.lines.append("")
        self.pause(seconds)

    def title_card(self) -> None:
        self.lines = []
        img = Image.new("RGB", (W, H), BG)
        draw = ImageDraw.Draw(img)
        draw.rounded_rectangle((18, 18, W - 18, H - 18), radius=16, fill=CARD, outline=CARD_EDGE, width=1)
        draw.text((70, 150), "Most councils give you an answer.", font=FONT_TITLE, fill=TEXT)
        draw.text((70, 205), "This one gives you the receipts.", font=FONT_TITLE, fill=GREEN)
        draw.text((70, 300), "Magpie Council — auditable multi-model decisions", font=FONT_SUB, fill=ACCENT)
        draw.text((70, 352), "3–12 models · verbatim evidence · human sign-off · ADR export", font=FONT_SMALL, fill=MUTED)
        draw.text((70, 410), "github.com/JohnWangggg/magpie-council", font=FONT, fill=TEXT)
        draw.text((70, 445), "npx skills add JohnWangggg/magpie-council --skill magpie-council", font=FONT_SMALL, fill=GREEN)
        for _ in range(FPS * 4):
            self.frames.append(img.copy())


def build() -> Timeline:
    t = Timeline()
    t.pause(0.4)
    t.add_line('$ magpie-council run -m fast --seats 3 --drafts 2 --criteria \\', reveal="type", cps=30)
    t.add_line('    "security=40,performance=30,cost=30" \\', reveal="type", cps=30, hold=0.05)
    t.add_line('    "Choose a session strategy for the auth service"', reveal="type", cps=30, hold=0.25)
    t.blank(0.2)
    for line in [
        "[council] provider=auto mode=fast seats=3 drafts=2 (up to 3x calls per seat)",
        "[progress 3/9] Round 1/2: Participant A finished",
        "[progress 6/9] Round 1/2: Participant B finished",
        "[progress 9/9] Round 1/2: Participant C finished",
        "[progress 9/9] Judging: synthesizing final verdict...",
    ]:
        t.add_line(line, hold=0.12)
    t.blank(0.25)
    t.add_line("### Summary", hold=0.1)
    t.add_line("Use signed server-side sessions; Redis only for hot sessions.", hold=0.3)
    t.blank(0.2)
    t.add_line("### Rubric", hold=0.1)
    for line in [
        "| Criterion   | Weight | Score | Rationale                  |",
        "| security    |     40 |     9 | signed, rotated, revocable |",
        "| performance |     30 |     8 | Redis fallback keeps p99   |",
        "| cost        |     30 |     7 | quota-aware, no new vendor |",
    ]:
        t.add_line(line, hold=0.08)
    t.blank(0.3)
    t.add_line("### Decision Evidence Ledger (hold 0 · revise 1 · adopt 2)", hold=0.1)
    t.add_line("- **C1 · adopt** — Use signed cookies, not JWTs in localStorage.", hold=0.12)
    t.add_line("  - [ok] Participant A r2: do not put long-lived tokens in localStorage", hold=0.12)
    t.add_line("  - [ok] Participant C r1: server-side sessions can be revoked immediately", hold=0.2)
    t.add_line("- **C2 · revise** — Add Redis only for hot sessions.", hold=0.12)
    t.add_line("  - [MISS] Participant B r?: full Redis is required for peak load", hold=0.4)
    t.blank(0.2)
    t.add_line('$ magpie-council claims 20261205-141734-c126e742 --decide C1=approve \\', reveal="type", cps=30)
    t.add_line('    --note "reviewed by security"', reveal="type", cps=30, hold=0.25)
    t.add_line("## C1 · adopt · operator", hold=0.12)
    t.add_line("- Judge recommendation: hold", hold=0.1)
    t.add_line("- Operator note: reviewed by security", hold=0.45)
    t.blank(0.2)
    t.add_line('$ magpie-council export 20261205-141734-c126e742 \\', reveal="type", cps=30)
    t.add_line('    --out docs/adr/0007-session-strategy.md', reveal="type", cps=30, hold=0.2)
    t.add_line("wrote docs/adr/0007-session-strategy.md", hold=0.6)
    t.title_card()
    return t


def main() -> None:
    OUT_DIR.mkdir(parents=True, exist_ok=True)
    t = build()
    print(f"frames={len(t.frames)} duration={len(t.frames)/FPS:.1f}s")

    gif_path = OUT_DIR / "demo.gif"
    first, rest = t.frames[0], t.frames[1:]
    first.save(gif_path, save_all=True, append_images=rest, duration=FRAME_MS, loop=0, optimize=True)

    # MP4 via ffmpeg for X (smaller, smoother).
    tmp = Path(tempfile.mkdtemp(prefix="council-demo-"))
    try:
        for i, frame in enumerate(t.frames):
            frame.save(tmp / f"frame{i:04d}.png")
        mp4_path = OUT_DIR / "demo.mp4"
        subprocess.run([
            "ffmpeg", "-y", "-loglevel", "error", "-framerate", str(FPS),
            "-i", str(tmp / "frame%04d.png"), "-c:v", "libx264",
            "-preset", "slow", "-crf", "20", "-pix_fmt", "yuv420p",
            "-movflags", "+faststart", str(mp4_path),
        ], check=True)
        print(f"wrote {gif_path} ({gif_path.stat().st_size/1e6:.1f} MB)")
        print(f"wrote {mp4_path} ({mp4_path.stat().st_size/1e6:.1f} MB)")
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


if __name__ == "__main__":
    main()
