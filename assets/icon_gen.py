# Renders assets/icon.svg and assets/icon-dev.svg to the PNGs
# mygo consumes (icon.png / icon-dev.png) at 1024x1024, transparent
# corners. Uses headless Chrome as the SVG rasterizer — gradients and
# filters render exactly as authored.
#
#   python assets/icon_gen.py
import subprocess, os, tempfile, sys

HERE = os.path.dirname(os.path.abspath(__file__))
CHROME_CANDIDATES = [
    r"C:\Program Files\Google\Chrome\Application\chrome.exe",
    r"C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe",
    r"C:\Program Files\Microsoft\Edge\Application\msedge.exe",
]


def render(chrome, svg, out):
    html = """<!doctype html><html><head><style>
html,body{margin:0;padding:0;overflow:hidden;background:transparent}
object{display:block}
</style></head><body>
<object data="%s" type="image/svg+xml" width="1024" height="1024"></object>
</body></html>""" % ("file:///" + svg.replace(os.sep, "/"))
    page = os.path.join(tempfile.gettempdir(), "gotta-icon-page.html")
    with open(page, "w", encoding="utf-8") as f:
        f.write(html)
    r = subprocess.run(
        [chrome, "--headless=new", "--disable-gpu", "--hide-scrollbars",
         "--default-background-color=00000000",
         "--screenshot=" + out, "--window-size=1024,1024",
         "file:///" + page.replace(os.sep, "/")],
        capture_output=True)
    if not os.path.exists(out):
        sys.exit(f"render failed: {r.stderr.decode(errors='replace')[:400]}")


def main():
    chrome = next((c for c in CHROME_CANDIDATES if os.path.exists(c)), None)
    if chrome is None:
        sys.exit("no headless Chrome/Edge found")
    for name in ("icon", "icon-dev"):
        svg = os.path.join(HERE, name + ".svg")
        out = os.path.join(HERE, name + ".png")
        render(chrome, svg, out)
        print("saved", out)


if __name__ == "__main__":
    main()
