#!/usr/bin/env python3
"""Sends the benchmark documents through a running paperlane and scores the fields it returns.

Usage: ADMIN_TOKEN=... BASE=http://127.0.0.1:8700 python3 -I bench/run.py <label> [set ...]
Results go to bench/results/<label>.jsonl; running again with the same label resumes.

The headline number is "wrong but marked ok": a wrong field on a document that
paperlane told the user needed no review.
"""
import difflib, json, os, pathlib, re, statistics, sys, time, urllib.request, uuid
from concurrent.futures import ThreadPoolExecutor

HERE = pathlib.Path(__file__).resolve().parent
B, T = os.environ.get("BASE", "http://127.0.0.1:8700"), os.environ["ADMIN_TOKEN"]
label, sets = sys.argv[1], sys.argv[2:] or ["invoices", "sroie", "cord"]
(HERE / "results").mkdir(exist_ok=True)
log = HERE / "results" / f"{label}.jsonl"


def call(method, path, headers, data=None):
    with urllib.request.urlopen(urllib.request.Request(B + path, data, headers, method=method), timeout=120) as r:
        return json.loads(r.read())


def date_parts(s):
    months = "jan feb mar apr may jun jul aug sep oct nov dec".split()
    out = []
    for t in re.findall(r"\d+|[a-z]+", str(s).lower()):
        if t.isdigit(): out.append(int(t) % 100 if len(t) == 4 else int(t))
        elif t[:3] in months: out.append(months.index(t[:3]) + 1)
    return sorted(out[:3])


def right(field, want, got):
    if got is None: return False
    if field in ("total", "tax"): return abs(float(got) - want) < 0.011
    if field == "item_count": return got == want
    if "date" in field: return date_parts(got) == date_parts(want)
    a, b = (re.sub(r"[^a-z0-9]", "", str(x).lower()) for x in (want, got))
    if field == "invoice_number": return a == b
    return a in b or b in a and len(b) > 5 or difflib.SequenceMatcher(None, a, b).ratio() > 0.85


def one(job):
    name, fname, spec, key = job
    b = uuid.uuid4().hex
    body = f'--{b}\r\nContent-Disposition: form-data; name="type"\r\n\r\n{spec["type"]}\r\n--{b}\r\nContent-Disposition: form-data; name="file"; filename="{fname}"\r\n\r\n'.encode()
    body += (HERE / "data" / name / fname).read_bytes() + f"\r\n--{b}--\r\n".encode()
    t0 = time.time()
    rid = call("POST", "/api/v1/records", {**key, "Content-Type": f"multipart/form-data; boundary={b}"}, body)["request_id"]
    while True:
        try:
            r = call("GET", f"/api/v1/records/{rid}", key)
        except OSError:  # the server or its database is restarting
            if time.time() - t0 > 900: raise
            time.sleep(3); continue
        if r["status"] in ("complete", "failed") or time.time() - t0 > 900: break
        time.sleep(1)
    data = r.get("data") or {}
    got = {f: (len(data.get("items") or []) if f == "item_count" else data.get(f)) for f in spec["expect"]}
    check = r.get("check") or {}
    return {"set": name, "file": fname, "status": r["status"], "error": r.get("error"), "seconds": round(time.time() - t0, 1),
            "state": check.get("state"), "to_review": r.get("to_review"), "headline": check.get("headline"), "expect": spec["expect"], "got": got,
            "correct": {f: r["status"] == "complete" and right(f, v, got[f]) for f, v in spec["expect"].items()}}


done = {}
if log.exists():
    done = {x["file"]: x for x in map(json.loads, log.read_text().splitlines())}
admin = {"Authorization": "Bearer " + T, "Content-Type": "application/json"}
acct = call("POST", "/admin/v1/accounts", admin, b'{"name":"bench"}')
key = {"X-API-Key": call("POST", f"/admin/v1/accounts/{acct['id']}/keys", admin, b'{"name":"bench"}')["api_key"]}
jobs = [(n, f, s, key) for n in sets for f, s in json.loads((HERE / "data" / n / "truth.json").read_text()).items() if f not in done]
with ThreadPoolExecutor(2) as pool, log.open("a") as out:
    for i, res in enumerate(pool.map(one, jobs), 1):
        done[res["file"]] = res
        out.write(json.dumps(res) + "\n"); out.flush()
        print(f"{i}/{len(jobs)} {res['file']} {res['seconds']}s {'ok' if all(res['correct'].values()) else 'WRONG ' + ','.join(k for k, v in res['correct'].items() if not v)}", flush=True)

for n in sets:
    rows = [x for x in done.values() if x["set"] == n]
    if not rows: continue
    print(f"\n== {n}: {len(rows)} documents, median {statistics.median(x['seconds'] for x in rows):.0f}s, {sum(x['status'] != 'complete' for x in rows)} failed")
    for f in dict.fromkeys(k for x in rows for k in x["correct"]):
        v = [x["correct"][f] for x in rows if f in x["correct"]]
        print(f"   {f:15} {100 * sum(v) / len(v):5.1f}%  ({sum(v)}/{len(v)})")
    clean = [x for x in rows if x["state"] == "ok" and not x["to_review"]]
    bad = [x for x in clean if not all(x["correct"].values())]
    print(f"   marked ok: {len(clean)}   wrong but marked ok: {len(bad)}")
