#!/usr/bin/env python3
"""Downloads public test documents with answer keys into bench/data/ (git-ignored).

  sroie     scanned shop receipts, Malaysia   CC BY 4.0  jsdnrs/ICDAR2019-SROIE
  cord      phone photos of receipts, Indonesia CC BY 4.0  naver-clova-ix/cord-v2
  sroie-heldout  40 more sroie receipts, kept out of tuning
  invoices  invoices, comma decimals          MIT        katanaml-org/invoices-donut-data-v1

Usage: python3 -I bench/fetch.py   (standard library only; skips what is already there)
"""
import json, pathlib, re, time, urllib.parse, urllib.request

DATA = pathlib.Path(__file__).resolve().parent / "data"
SETS = {"sroie": ("jsdnrs/ICDAR2019-SROIE", 40), "cord": ("naver-clova-ix/cord-v2", 30), "invoices": ("katanaml-org/invoices-donut-data-v1", 26),
        "sroie-heldout": ("jsdnrs/ICDAR2019-SROIE", 40)}
OFFSET = {"sroie-heldout": 100}


def get(url):
    for attempt in range(5):
        try:
            with urllib.request.urlopen(urllib.request.Request(url, headers={"User-Agent": "bench-fetch"}), timeout=60) as r:
                return r.read()
        except OSError:
            if attempt == 4: raise
            time.sleep(3 * (attempt + 1))


def number(s):
    """A printed amount as a float, whichever of . and , is the decimal mark."""
    s = re.sub(r"[^\d.,-]", "", str(s))
    if not re.search(r"\d", s): return None
    m = re.search(r"[.,](\d{1,2})$", s)
    whole, frac = (s[:m.start()], m[1]) if m else (s, "0")
    neg = whole.startswith("-")
    v = float((re.sub(r"\D", "", whole) or "0") + "." + frac)
    return -v if neg else v


def truth(name, row):
    if name.startswith("sroie"):
        e = row["entities"]
        return "receipt", {"merchant": e.get("company"), "date": e.get("date"), "total": number(e.get("total", ""))}
    gt = json.loads(row["ground_truth"])["gt_parse"]
    if name == "cord":
        t = gt.get("total") or {}
        t = t[0] if isinstance(t, list) else t
        p = t.get("total_price")
        return "receipt", {"total": number(p[0] if isinstance(p, list) else p) if p else None}
    h, s = gt["header"], gt["summary"]
    return "invoice", {"invoice_number": h.get("invoice_no"), "invoice_date": h.get("invoice_date"),
                       "tax": number(s.get("total_vat", "")), "total": number(s.get("total_gross_worth", "")), "item_count": len(gt["items"])}


for name, (repo, want) in SETS.items():
    out = DATA / name
    out.mkdir(parents=True, exist_ok=True)
    keyfile = out / "truth.json"
    keys = json.loads(keyfile.read_text()) if keyfile.exists() else {}
    if len(keys) >= want:
        print(f"{name}: {len(keys)} already here"); continue
    q = urllib.parse.urlencode({"dataset": repo, "config": "default", "split": "test", "offset": OFFSET.get(name, 0), "length": want})
    for i, item in enumerate(json.loads(get("https://datasets-server.huggingface.co/rows?" + q))["rows"]):
        kind, expect = truth(name, item["row"])
        expect = {k: v for k, v in expect.items() if v not in (None, "")}
        if not expect: continue
        blob = get(item["row"]["image"]["src"])
        ext = "png" if blob[:4] == b"\x89PNG" else "jpg" if blob[:2] == b"\xff\xd8" else None
        if not ext: continue
        fname = f"{name}-{i:03}.{ext}"
        (out / fname).write_bytes(blob)
        keys[fname] = {"type": kind, "expect": expect}
        keyfile.write_text(json.dumps(keys, indent=1))
    print(f"{name}: {len(keys)} documents")
