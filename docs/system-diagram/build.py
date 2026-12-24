#!/usr/bin/env python3
"""Draw the homelab's system diagram.

This file is the diagram's source. Every card, arrow and label below is
placed by hand in px, and the script writes it three ways:

    build.py                 docs/system-diagram/system-diagram.png, the
                             picture docs/system-diagram.md shows. Needs Node
                             with Playwright and its Chromium
    build.py --html FILE     the same page as plain HTML, to open in a browser
    build.py --canvas DIR    DIR/project/Main.dc.html and canvas.json, for a
                             Claude design canvas, where each box can be
                             dragged and retyped

Why hand-placed and not Mermaid: an auto-layout of this many edges crossed
itself everywhere (the first version of docs/system-diagram.md). Here the
rule is that an arrow is a flow between two parts of the homelab, and it must
run straight along a row or a column, or through a gap, never across a card.
Ways in from outside are coloured chips on the card they reach, and the
outside services list who uses them, so neither needs an arrow.

To change it:

1. Add, move or retype a card with card(). Cards sit on the grid: columns C
   inside the host panels, rows R (NAS) and M (Mac Studio).
2. Join two cards with seg(tail, tip). Arrows do not follow cards: when a
   card moves, work out every seg() that touches it again. A tip stops 1px
   short of the card it points at, so `b['l'] - 1` or `b['r'] + 1`.
3. Run build.py and look at the PNG before committing it with this file.

Python standard library only.
"""
import argparse
import datetime
import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))

# ---------------------------------------------------------------- the look

INK = '#0F172A'
MUTED = '#475569'          # 7:1 on white, so it passes at 12px
LINE = '#64748B'
GROUND = '#F4F5F7'
FONTS = ('https://fonts.googleapis.com/css2?family=Inter:wght@400;500;600'
         '&amp;family=JetBrains+Mono:wght@400;500'
         '&amp;family=Space+Grotesk:wght@500;600;700&amp;display=swap')

# The ways in: (text colour, chip fill, dot, words)
WAYS = {
    'bridge':  ('#9A3412', '#FFEDD5', '#EA580C', 'dials out to the bridge'),
    'funnel':  ('#9D174D', '#FCE7F3', '#DB2777', 'in through Funnel'),
    'tailnet': ('#3730A3', '#E0E7FF', '#4F46E5', 'on the tailnet'),
}
# Card tints: (fill, border)
KIND = {
    'plain': ('#FFFFFF', '#D5DAE1'),
    'agent': ('#FFF7ED', '#FDBA74'),   # runs a Claude Code agent
    'priv':  ('#FEF2F2', '#FCA5A5'),   # touches the Docker socket
    'store': ('#F0FDF4', '#86EFAC'),   # data at rest
    'ghost': ('#FFFFFF', '#CBD5E1'),   # on the host, not in this repo
    'ext':   ('#F8FAFC', '#D5DAE1'),   # an outside service
}

bands, arrows, cards, labels = [], [], [], []
_marker = [0]


def chip(way, top=10):
    fg, bg, dot, words = WAYS[way]
    return (f'<span style="display: inline-block; margin-top: {top}px; '
            f'padding: 3px 10px 3px 8px; border-radius: 999px; background: {bg}; '
            f'color: {fg}; font-size: 12px; line-height: 18px; font-weight: 600">'
            f'<span style="display: inline-block; width: 7px; height: 7px; '
            f'border-radius: 50%; background: {dot}; margin-right: 6px; '
            f'vertical-align: 1px"></span>{words}</span>')


def card(l, t, w, h, name, role='', kind='plain', way=None, center=False, mono=None):
    """A box. Returns its edges and centre for seg()."""
    fill, border = KIND[kind]
    style = 'dashed' if kind == 'ghost' else 'solid'
    shadow = '' if kind == 'ghost' else '; box-shadow: 0 1px 2px rgba(15,23,42,0.06)'
    colour = MUTED if kind == 'ghost' else INK
    inner = (f'<b style="font-family: \'Space Grotesk\', sans-serif; '
             f'font-size: 17px; color: {colour}">{name}</b>')
    if mono:
        inner += (f'<br><span style="font-family: \'JetBrains Mono\', monospace; '
                  f'font-size: 12px; color: {MUTED}">{mono}</span>')
    if role:
        inner += (f'<br><span style="font-size: 13px; line-height: 18px; '
                  f'color: {MUTED}">{role}</span>')
    if way:
        inner += '<br>' + chip(way)
    cards.append(
        f'<div style="position: absolute; left: {l}px; top: {t}px; width: {w}px; '
        f'height: {h}px; box-sizing: border-box; padding: 14px 16px; display: flex; '
        f'align-items: center; justify-content: {"center" if center else "flex-start"}; '
        f'text-align: {"center" if center else "left"}; background: {fill}; '
        f'border: 1px {style} {border}; border-radius: 14px{shadow}">'
        f'<span style="display: block; line-height: 20px">{inner}</span></div>')
    return dict(l=l, t=t, w=w, h=h, r=l + w, b=t + h, cx=l + w // 2, cy=t + h // 2)


def seg(x1, y1, x2, y2, name=None, head=True, dashed=False):
    """One straight arrow from its tail (x1, y1) to its tip (x2, y2).

    A bent arrow is several of these, the head on the last only; give the
    others head=False and no name, so a screen reader skips them."""
    assert x1 == x2 or y1 == y2, 'arrows run along a row or a column'
    _marker[0] += 1
    i = _marker[0]
    h = 4 if head else 0
    style = (f'overflow: visible; fill: none; stroke: {LINE}; stroke-width: 2; '
             f'stroke-linecap: round; stroke-linejoin: round'
             + ('; stroke-dasharray: 6 6' if dashed else ''))
    if y1 == y2:
        n = abs(x2 - x1)
        box = f'left: {min(x1, x2)}px; top: {y1 - 4}px; width: {n}px; height: 8px'
        d = f'M 0 4 L {n - h} 4' if x2 > x1 else f'M {n} 4 L {h} 4'
        w, ht = n, 8
    else:
        n = abs(y2 - y1)
        box = f'left: {x1 - 4}px; top: {min(y1, y2)}px; width: 8px; height: {n}px'
        d = f'M 4 0 L 4 {n - h}' if y2 > y1 else f'M 4 {n} L 4 {h}'
        w, ht = 8, n
    a11y = f'role="img" aria-label="{name}"' if name else 'aria-hidden="true"'
    defs = end = ''
    if head:
        defs = (f'<defs><marker id="dc-arrow-head-filled-{i}" orient="auto" '
                f'markerWidth="5" markerHeight="5" refX="2" refY="2" overflow="visible">'
                f'<path d="M0 0 L4 2 L0 4 Z" fill="{LINE}" stroke="none" '
                f'style="stroke: none; fill: {LINE}; fill: context-stroke"/></marker></defs>')
        end = f' marker-end="url(#dc-arrow-head-filled-{i})"'
    arrows.append(f'<svg {a11y} width="{w}" height="{ht}" viewBox="0 0 {w} {ht}" '
                  f'preserveAspectRatio="none" style="position: absolute; {box}; {style}">'
                  f'{defs}<path d="{d}"{end}></path></svg>')


def label(text, l, t, w=None):
    """A few words on an arrow. Keep it 8px clear of every line and card."""
    w = w or round(len(text) * 7.2) + 8
    labels.append(f'<div style="position: absolute; left: {round(l)}px; top: {t}px; '
                  f'width: {w}px; text-align: center; font-size: 12px; line-height: 16px; '
                  f'font-weight: 500; color: {MUTED}">{text}</div>')


def gap_label(text, x_left, x_right, y, below=False):
    """A label centred in the gap between two cards, above (or below) the line at y."""
    w = round(len(text) * 7.2) + 8
    label(text, (x_left + x_right) / 2 - w / 2, y + 12 if below else y - 28, w)


def heading(text, l, t, sub=None, w=520):
    s = (f'<div style="position: absolute; left: {l}px; top: {t}px; width: {w}px">'
         f'<span style="display: block"><b style="font-family: \'Space Grotesk\', '
         f'sans-serif; font-size: 22px; line-height: 28px; color: {INK}">{text}</b>')
    if sub:
        s += (f'<br><span style="font-family: \'JetBrains Mono\', monospace; '
              f'font-size: 12px; line-height: 20px; color: {MUTED}">{sub}</span>')
    labels.append(s + '</span></div>')


def band(l, t, w, h):
    """A host's panel. Drawn first, so it sits under everything."""
    bands.append(f'<div style="position: absolute; left: {l}px; top: {t}px; '
                 f'width: {w}px; height: {h}px; box-sizing: border-box; '
                 f'background: #FFFFFF; border: 1px solid #E2E6EC; border-radius: 24px"></div>')


# ---------------------------------------------------------------- the grid

CW, CH = 232, 152          # a stack's card
G = 96                     # gap between columns, wide enough for a label
C = [608, 608 + CW + G, 608 + 2 * (CW + G)]     # host columns
P = CH + 48                # row pitch
R = [312, 312 + P, 312 + 2 * P]                  # NAS rows
M = [1216, 1216 + P]                             # Mac Studio rows
PANEL_L, PANEL_W = C[0] - 40, 3 * CW + 2 * G + 80
OX, OW, OH = PANEL_L + PANEL_W + 80, 264, 112    # outside services
W, H = OX + OW + 64, 1780

# ---------------------------------------------------------------- the boxes

band(PANEL_L, 232, PANEL_W, 808)
band(PANEL_L, 1104, PANEL_W, 504)
heading('Me', 64, 248, w=200)
heading('Ways in', 320, 248, w=240)
heading('QNAP NAS', 608, 256, 'IoT VLAN 3 · 192.168.3.2 · kyles-nas', 560)
heading('Mac Studio', 608, 1128, 'VLAN 5 · 192.168.40.2 · mac-studio', 560)
heading('Outside services', OX, 248, w=OW)

iphone = card(64, R[0] + 28, 176, 96, 'iPhone', 'Claude · ChatGPT · Obsidian')
macbook = card(64, R[2] + 28, 176, 96, 'MacBook', 'SSH · Screen Sharing')
bridge = card(320, R[0], 208, CH, 'Anthropic · OpenAI', 'Remote Control bridges, and claude.ai', way='bridge')
funnel = card(320, R[1], 208, CH, 'Tailscale Funnel',
              'Public HTTPS to the MCP servers, OAuth via WorkOS', way='funnel')
tailnet = card(320, R[2], 208, CH, 'Tailnet', 'tailscale serve, Tailscale SSH', way='tailnet')

# NAS
ovault = card(C[0], R[0], CW, CH, 'obsidian-vault',
              'vault-claude: vault, no web. vault-research: web, no vault', 'agent', 'bridge')
vault = card(C[1], R[0], CW, CH, '/vault', 'The Obsidian vault on disk, snapshotted and backed up', 'store')
vmcp = card(C[2], R[0], CW, CH, 'vault-mcp', 'The vault as an MCP server for voice mode', way='funnel')
gmcp = card(C[0], R[1], CW, CH, 'gmail-mcp',
            'Sends as a verified alias, labels digests, lets the brief read', way='funnel')
brief = card(C[1], R[1], CW, CH, 'daily-brief',
             'The news and your day, voiced, on Spotify and by email', 'agent')
mailer = card(C[2], R[1], CW, CH, 'mailer', 'Send-only SMTP relay. The one Gmail send credential')
dash = card(C[0], R[2], CW, CH, 'dashboard', 'What runs, what is stale. Deploy and restart', 'priv', 'tailnet')
sock = card(C[1], R[2], CW, CH, 'Docker socket', kind='priv', center=True)
mon = card(C[2], R[2], CW, CH, 'monitoring', 'Beszel hub, alerts, weekly report', way='tailnet')
others = card(C[1], R[2] + CH + 48, CW, 88, 'Not in this repo',
              'home-assistant, esphome, matter-server', 'ghost')

# Mac Studio
rc = card(C[0], M[0], CW, CH, 'Remote Control',
          'worker’s Claude and Codex sessions, which build and test iOS', 'agent', 'bridge')
ship = card(C[1], M[0], CW, CH, 'app-store · builds', 'TestFlight uploads, ad hoc installs', way='tailnet')
bagent = card(C[2], M[0], CW, CH, 'beszel-agent', 'Runs as nobody, answers only the hub’s key')
card(C[0], M[1], CW, CH, 'diag-mcp', 'Read-only disk, memory, CI and Docker figures', way='funnel')
card(C[1], M[1], CW, CH, 'Shared CI', 'Two Tart VM runner slots for GitHub Actions')
card(C[2], M[1], CW, CH, 'Colima · mac-usage', 'Linux VM for the sessions; usage and cost report')

# Outside services, each with who uses it
y = R[0]
for name, sub, users in [
        ('Google', 'Gmail API and Drive', 'mailer, gmail-mcp, vault backups'),
        ('Obsidian Sync', None, 'vault-sync, your devices'),
        ('The web', None, 'vault-research, daily-brief'),
        ('Spotify', None, 'daily-brief’s podcast'),
        ('WorkOS AuthKit', None, 'vault-mcp, gmail-mcp, diag-mcp'),
        ('GitHub', 'Actions, GHCR, Pages', 'Shared CI, dashboard updates'),
        ('App Store Connect', None, 'app-store'),
        ('healthchecks.io', None, 'monitoring, daily-brief, Shared CI')]:
    card(OX, y, OW, OH, name, 'Used by ' + users, 'ext', mono=sub)
    y += OH + 16

# ---------------------------------------------------------------- the arrows

# Me to the ways in. iPhone to the tailnet bends down the gap at x = 280.
seg(iphone['r'], iphone['t'] + 32, bridge['l'] - 1, iphone['t'] + 32,
    'From iPhone to Anthropic and OpenAI, to drive the agents')
seg(iphone['r'], iphone['t'] + 64, 280, iphone['t'] + 64, head=False)
seg(280, iphone['t'] + 64, 280, tailnet['t'] + 48, head=False)
seg(280, tailnet['t'] + 48, tailnet['l'] - 1, tailnet['t'] + 48, 'From iPhone to the tailnet')
seg(macbook['r'], macbook['t'] + 64, tailnet['l'] - 1, macbook['t'] + 64, 'From MacBook to the tailnet')
seg(bridge['cx'], bridge['b'], bridge['cx'], funnel['t'] - 1,
    'From claude.ai to Tailscale Funnel, for connectors')
label('connectors', bridge['cx'] + 12, bridge['b'] + 16)

# NAS
seg(ovault['r'], ovault['cy'], vault['l'] - 1, ovault['cy'], 'From obsidian-vault to /vault')
seg(vmcp['l'], vmcp['cy'], vault['r'] + 1, vmcp['cy'], 'From vault-mcp to /vault')
seg(brief['cx'], brief['t'], brief['cx'], vault['b'] + 1,
    'From daily-brief to one folder of /vault, read-only')
label('one folder', brief['cx'] + 12, vault['b'] + 16)
seg(brief['r'], brief['cy'], mailer['l'] - 1, brief['cy'],
    'From daily-brief to mailer, over an internal network')
gap_label('sends', brief['r'], mailer['l'], brief['cy'])
seg(brief['l'], brief['cy'], gmcp['r'] + 1, brief['cy'],
    'From daily-brief to gmail-mcp, read-only, over an internal network')
gap_label('reads mail', gmcp['r'], brief['l'], brief['cy'])
seg(mon['cx'], mon['t'], mon['cx'], mailer['b'] + 1,
    'From monitoring to mailer, alerts and the weekly report')
label('alerts', mon['cx'] + 12, mailer['b'] + 16)
seg(dash['r'], dash['cy'], sock['l'] - 1, dash['cy'],
    'From dashboard to the Docker socket, which it can act through')
gap_label('acts', dash['r'], sock['l'], dash['cy'])
seg(mon['l'], mon['cy'], sock['r'] + 1, mon['cy'],
    'From monitoring to the Docker socket, four GET routes through a proxy')
gap_label('reads', sock['r'], mon['l'], mon['cy'])
seg(sock['cx'], sock['b'], sock['cx'], others['t'] - 1,
    'From the Docker socket to the containers this repo does not manage', dashed=True)

# NAS to Mac Studio: the hub pulls the agent
seg(mon['cx'], mon['b'], mon['cx'], bagent['t'] - 1,
    'From monitoring’s hub to the Mac Studio’s beszel-agent, over SSH on port 45876')
label('SSH :45876', mon['cx'] + 12, 1064)

# Mac Studio
seg(rc['r'], rc['cy'], ship['l'] - 1, rc['cy'], 'From Remote Control sessions to app-store and builds')
gap_label('ships', rc['r'], ship['l'], rc['cy'])

# ---------------------------------------------------------------- legend

LY = 1664
legend = [f'<div style="position: absolute; left: 64px; top: {LY}px; '
          f'width: {W - 128}px; height: 1px; background: #E2E6EC"></div>']
seg(64, LY + 40, 111, LY + 40, 'Legend: an arrow is a flow inside the homelab')
labels.append(f'<div style="position: absolute; left: 124px; top: {LY + 30}px; width: 300px; '
              f'font-size: 13px; line-height: 20px; color: {MUTED}">'
              f'A flow between parts of the homelab</div>')
x = 440
for way in WAYS:
    labels.append(f'<div style="position: absolute; left: {x}px; top: {LY + 24}px; '
                  f'height: 32px; display: flex; align-items: center">{chip(way, 0)}</div>')
    x += 210
for kind, words in [('agent', 'Runs a coding agent'),
                    ('priv', 'Touches the Docker socket'),
                    ('store', 'Data at rest')]:
    fill, border = KIND[kind]
    labels.append(f'<div style="position: absolute; left: {x}px; top: {LY + 28}px; width: 230px; '
                  f'display: flex; align-items: center; gap: 8px; font-size: 13px; '
                  f'line-height: 20px; color: {MUTED}"><span style="display: inline-block; '
                  f'width: 18px; height: 18px; border-radius: 5px; background: {fill}; '
                  f'border: 1px solid {border}"></span><span>{words}</span></div>')
    x += 232

title = (f'<div style="position: absolute; left: 64px; top: 64px; width: 1100px">'
         f'<h1 style="margin: 0; font-family: \'Space Grotesk\', sans-serif; font-size: 48px; '
         f'line-height: 56px; letter-spacing: -0.02em; color: {INK}">Homelab</h1>'
         f'<p style="margin: 8px 0 0; font-size: 16px; line-height: 24px; color: {MUTED}">'
         f'Two hosts, every stack on them, how each is reached and what it talks to. '
         f'Arrows are flows inside the homelab; a coloured chip is the way in from outside.</p></div>')

# Paint order is click order on the canvas: panels, arrows, cards, words.
ROOT = (f'<div id="diagram" style="position: relative; width: {W}px; height: {H}px; '
        f'background: {GROUND}; font-family: Inter, system-ui, sans-serif; color: {INK}; '
        f'overflow: hidden">\n'
        + '\n'.join(bands + legend + arrows + cards + [title] + labels)
        + '\n</div>')

# ---------------------------------------------------------------- output


def standalone():
    return f'''<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Homelab system diagram</title>
<link rel="stylesheet" href="{FONTS}">
<style>body{{margin:0}}</style>
</head>
<body>
{ROOT}
</body>
</html>
'''


def canvas_page():
    return f'''<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Homelab system diagram</title>
<script src="./support.js"></script>
</head>
<body>
<x-dc>
<helmet>
<link rel="stylesheet" href="{FONTS}">
<style>
body{{margin:0}}
a{{color:#4338CA}}a:hover{{color:#312E81}}
</style>
</helmet>
{ROOT}
</x-dc>
<script type="text/x-dc" data-dc-script data-props='{{"$preview":{{"width":{W},"height":{H}}}}}'>
class Component extends DCLogic {{
renderVals() {{
return {{}};
}}
}}
</script>
</body>
</html>
'''


RENDER = r'''
const { chromium } = require('playwright');
(async () => {
  const [html, png] = process.argv.slice(1);
  const browser = await chromium.launch(
    process.env.CHROMIUM ? { executablePath: process.env.CHROMIUM } : {});
  const page = await browser.newPage({ deviceScaleFactor: 2 });
  await page.goto('file://' + html);
  await page.evaluate(() => document.fonts.ready);
  await page.locator('#diagram').screenshot({ path: png });
  await browser.close();
})().catch((e) => { console.error(e.message); process.exit(1); });
'''


def main():
    ap = argparse.ArgumentParser(description=__doc__.split('\n')[0])
    ap.add_argument('--html', metavar='FILE', help='write the page as plain HTML instead')
    ap.add_argument('--canvas', metavar='DIR', help='write a design canvas’s project/ files instead')
    args = ap.parse_args()

    if args.html:
        with open(args.html, 'w') as f:
            f.write(standalone())
        return
    if args.canvas:
        os.makedirs(os.path.join(args.canvas, 'project'), exist_ok=True)
        with open(os.path.join(args.canvas, 'project', 'Main.dc.html'), 'w') as f:
            f.write(canvas_page())
        now = datetime.datetime.now(datetime.timezone.utc).strftime('%Y-%m-%dT%H:%M:%SZ')
        index = {'v': 3, 'createdOnFiles': {'v': 1, 'at': now},
                 'title': 'Homelab system diagram', 'launch': {'view': 'canvas'}, 'pages': [],
                 'boards': {'Main.dc.html': {'x': 0, 'y': 0, 'w': W, 'h': H, 'title': 'Homelab'}},
                 'order': ['Main.dc.html'], 'notes': {}, 'designSystems': []}
        with open(os.path.join(args.canvas, 'project', 'canvas.json'), 'w') as f:
            json.dump(index, f, indent=1)
        return

    png = os.path.join(HERE, 'system-diagram.png')
    with tempfile.TemporaryDirectory() as tmp:
        html = os.path.join(tmp, 'diagram.html')
        with open(html, 'w') as f:
            f.write(standalone())
        done = subprocess.run(['node', '-e', RENDER, html, png])
    if done.returncode:
        sys.exit('render failed: needs Node with Playwright; set CHROMIUM to a Chromium binary if it has none')
    print(png)


if __name__ == '__main__':
    main()
