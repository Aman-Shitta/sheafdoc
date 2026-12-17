#!/usr/bin/env python3
"""End-to-end test against a running Paperlane (standard library only).

Usage: scripts/e2e.py            reads ADMIN_TOKEN and LISTEN_ADDR from .env
"""
import json, os, pathlib, time, urllib.error, urllib.request, uuid

ROOT = pathlib.Path(__file__).resolve().parent.parent
env = dict(l.split("=", 1) for l in (ROOT / ".env").read_text().splitlines() if "=" in l and not l.startswith("#"))
BASE = os.environ.get("BASE") or "http://" + env.get("LISTEN_ADDR", "127.0.0.1:8700")
passed, failed = [], []


def check(name, cond, detail=""):
    (passed if cond else failed).append(name)
    print(("  ok   " if cond else "  FAIL ") + name + ("" if cond else f"  {detail}"))


def make_pdf(pages):
    objs = ["<< /Type /Catalog /Pages 2 0 R >>", None, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"]
    kids = []
    for lines in pages:
        body = "".join(f"BT /F1 {size} Tf {x[0] if x else 60} {y} Td ({text}) Tj ET\n" for text, size, y, *x in lines)
        objs.append(f"<< /Length {len(body)} >>\nstream\n{body}endstream")
        objs.append(f"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Resources << /Font << /F1 3 0 R >> >> /Contents {len(objs)} 0 R >>")
        kids.append(f"{len(objs)} 0 R")
    objs[1] = f"<< /Type /Pages /Kids [{' '.join(kids)}] /Count {len(kids)} >>"
    out, offsets = b"%PDF-1.4\n", []
    for i, o in enumerate(objs, 1):
        offsets.append(len(out))
        out += f"{i} 0 obj\n{o}\nendobj\n".encode()
    xref = len(out)
    out += f"xref\n0 {len(objs)+1}\n0000000000 65535 f \n".encode()
    out += "".join(f"{o:010d} 00000 n \n" for o in offsets).encode()
    return out + f"trailer\n<< /Size {len(objs)+1} /Root 1 0 R >>\nstartxref\n{xref}\n%%EOF".encode()


PDF = make_pdf([
    [("INVOICE INV-20481", 24, 720), ("Vendor: Northwind Office Supplies", 13, 680), ("Bill to: Contoso Clinic", 13, 660),
     ("Email: billing@northwind-supplies.com", 13, 640), ("Item: A4 paper, 20 boxes    480.00", 13, 600),
     ("Item: Toner cartridge, 3    255.50", 13, 580), ("Total due: 735.50 USD", 16, 540)],
    [("Payment terms", 20, 720), ("Payment is due within 30 days of 2026-03-15.", 13, 680)],
])
(ROOT / ".run" / "sample.pdf").write_bytes(PDF)


def call(method, path, key=None, form=None, js=None, admin=False, files=None):
    headers, data = {}, None
    if key:
        headers["X-API-Key"] = key
    if admin:
        headers["Authorization"] = "Bearer " + env["ADMIN_TOKEN"]
    if js is not None:
        data, headers["Content-Type"] = json.dumps(js).encode(), "application/json"
    if form is not None or files:
        b = uuid.uuid4().hex
        data = b"".join(f'--{b}\r\nContent-Disposition: form-data; name="{k}"\r\n\r\n{v}\r\n'.encode() for k, v in (form or {}).items())
        for k, (name, blob) in (files or {}).items():
            data += f'--{b}\r\nContent-Disposition: form-data; name="{k}"; filename="{name}"\r\n\r\n'.encode() + blob + b"\r\n"
        data += f"--{b}--\r\n".encode()
        headers["Content-Type"] = f"multipart/form-data; boundary={b}"
    try:
        with urllib.request.urlopen(urllib.request.Request(BASE + path, data, headers, method=method), timeout=120) as r:
            raw = r.read()
            return r.status, (json.loads(raw) if "application/json" in r.headers.get("Content-Type", "") else raw)
    except urllib.error.HTTPError as e:
        raw = e.read()
        try:
            return e.code, json.loads(raw)
        except ValueError:
            return e.code, raw


def customer(name, limit=0):
    _, a = call("POST", "/admin/v1/accounts", admin=True, js={"name": name, "monthly_page_limit": limit})
    _, k = call("POST", f"/admin/v1/accounts/{a['id']}/keys", admin=True, js={"name": "e2e"})
    return a["id"], k["api_key"], k["key"]["id"]


def wait(key, kind, rid, seconds=600):
    start = time.time()
    while time.time() - start < seconds:
        _, r = call("GET", f"/api/v1/{kind}/{rid}", key)
        if r.get("status") in ("complete", "failed"):
            return r, time.time() - start
        time.sleep(1)
    raise SystemExit("timed out")


code, h = call("GET", "/health")
check("health: databases and model up", code == 200 and h["ok"], h)

print("auth")
check("no key is rejected", call("GET", "/api/v1/account")[0] == 401)
check("bad key is rejected", call("GET", "/api/v1/account", "pl_nope")[0] == 401)
check("admin needs token", call("GET", "/admin/v1/accounts")[0] == 401)
acct, key, key_id = customer("e2e-main")
_, other, _ = customer("e2e-other")

print("convert")
code, sub = call("POST", "/api/v1/convert", key, form={"output_format": "markdown,html,json,chunks"}, files={"file": ("invoice.pdf", PDF)})
check("submit accepted", code == 200 and sub["page_count"] == 2, sub)
res, secs = wait(key, "convert", sub["request_id"])
check("conversion completes", res["status"] == "complete", res.get("error"))
print(f"       2 pages in {secs:.1f}s")
md = res.get("markdown", "")
for want in ("INV-20481", "Northwind", "735.50", "Payment terms"):
    check(f"markdown contains {want}", want in md, md[:300])
check("output is kept page by page", len(res.get("markdown_pages", [])) == 2 and len(res.get("html_pages", [])) == 2 and "Payment terms" in res["markdown_pages"][1] and "Payment terms" not in res["markdown_pages"][0], res.get("markdown_pages"))
check("no page failed", res.get("failed_pages") == [], res.get("failed_pages"))
for who, label in ((key, "retry of a readable page is refused"), (other, "other account cannot retry")):
    check(label, call("POST", f"/api/v1/requests/{sub['request_id']}/pages/0/retry", who, js={})[0] == 404)
check("all formats returned", all(k in res for k in ("html", "json", "chunks", "pages")))
if h["model"].startswith("chandra"):
    check("blocks carry bounding boxes", any(c.get("bbox") for c in res.get("chunks", [])))
code, img = call("GET", f"/api/v1/requests/{sub['request_id']}/pages/0/image", key)
check("page image renders", code == 200 and img[:4] == b"\x89PNG")
check("other account cannot read result", call("GET", f"/api/v1/convert/{sub['request_id']}", other)[0] == 404)
check("other account cannot read page image", call("GET", f"/api/v1/requests/{sub['request_id']}/pages/0/image", other)[0] == 404)
check("other account cannot delete", call("DELETE", f"/api/v1/requests/{sub['request_id']}", other)[0] == 404)

print("extract")
schema = {"type": "object", "properties": {"invoice_number": {"type": "string"}, "vendor": {"type": "string"},
          "email": {"type": "string"}, "total": {"type": "number"},
          "items": {"type": "array", "items": {"type": "object", "properties": {"name": {"type": "string"}, "amount": {"type": "number"}}, "required": ["name", "amount"]}}},
          "required": ["invoice_number", "vendor", "email", "total", "items"]}
code, sch = call("POST", "/api/v1/extract_schemas", key, js={"name": "invoice", "page_schema": json.dumps(schema)})
check("schema saved", code == 201, sch)
path = f"/api/v1/extract_schemas/{sch.get('schema_id')}"
body = {"name": "invoice v2", "page_schema": json.dumps(schema)}
check("schema updated", call("PUT", path, key, js=body)[0] == 200)
check("other account cannot update schema", call("PUT", path, other, js=body)[0] == 404)
code, ex = call("POST", "/api/v1/extract", key, form={"schema_id": sch.get("schema_id", ""), "checkpoint_id": sub["request_id"]})
check("extract from checkpoint accepted", code == 200, ex)
res, secs = wait(key, "extract", ex["request_id"])
check("extraction completes", res["status"] == "complete", res.get("error"))
if res["status"] == "complete":
    got = json.loads(res["extraction_schema_json"])
    print(f"       {secs:.1f}s -> {json.dumps(got)}")
    check("invoice number", got["invoice_number"] == "INV-20481", got)
    check("total", got["total"] == 735.5, got)
    check("email", got["email"] == "billing@northwind-supplies.com", got)
    check("two items", len(got["items"]) == 2, got)
    check("citations present", bool(res["citations"]["fields"]), res["citations"])
code, ex2 = call("POST", "/api/v1/extract", key, form={"page_schema": json.dumps(schema), "page_range": "0"}, files={"file": ("invoice.pdf", PDF)})
res, _ = wait(key, "extract", ex2["request_id"])
check("extract straight from file", res["status"] == "complete" and res["page_count"] == 1, res)

print("schema from a description")
code, d = call("POST", "/api/v1/extract_schemas/draft", key, js={"prompt": "invoice number, vendor, every line item with name and amount, and the total"})
check("draft accepted", code == 200, d)
props = json.loads(d.get("page_schema", "{}")).get("properties", {})
rows_field = [p for p in props.values() if p.get("items", {}).get("type") == "object"]
check("draft has a list of objects", len(rows_field) == 1, props)
check("draft keeps the single values", {"invoice_number", "vendor", "total"} <= set(props) and props["total"]["type"] == "number", props)
check("draft types money as number", bool(rows_field) and rows_field[0]["items"]["properties"].get("amount", {}).get("type") == "number", props)
code, dx = call("POST", "/api/v1/extract", key, form={"page_schema": d.get("page_schema", ""), "checkpoint_id": sub["request_id"]})
res, _ = wait(key, "extract", dx["request_id"])
check("drafted schema extracts", res["status"] == "complete", res.get("error"))
print(f"       -> {res.get('extraction_schema_json')}")
check("empty prompt rejected", call("POST", "/api/v1/extract_schemas/draft", key, js={"prompt": " "})[0] == 400)
check("draft needs a key", call("POST", "/api/v1/extract_schemas/draft", js={"prompt": "x"})[0] == 401)

print("rejections")
bad = [("non document", {}, {"file": ("x.pdf", b"hello")}), ("bad format", {"output_format": "docx"}, {"file": ("a.pdf", PDF)}),
       ("bad page range", {"page_range": "7"}, {"file": ("a.pdf", PDF)}), ("no file", {"output_format": "markdown"}, None),
       ("private file_url", {"file_url": BASE + "/health"}, None), ("metadata file_url", {"file_url": "http://169.254.169.254/latest"}, None),
       ("file scheme url", {"file_url": "file:///etc/passwd"}, None)]
for name, form, files in bad:
    code, r = call("POST", "/api/v1/convert", key, form=form, files=files)
    check(name + " rejected", code == 400, (code, r))
code, r = call("POST", "/api/v1/extract", key, form={"page_schema": "{}"}, files={"file": ("a.pdf", PDF)})
check("empty schema rejected", code == 400, r)

print("billing and keys")
_, a = call("GET", "/api/v1/account", key)
check("pages metered", a["account"]["pages_this_month"] == 7, a["account"])
_, tiny, _ = customer("e2e-quota", 1)
code, r = call("POST", "/api/v1/convert", tiny, files={"file": ("a.pdf", PDF)})
check("quota enforced", code == 429, (code, r))
check("cannot revoke the key in use", call("DELETE", f"/api/v1/keys/{key_id}", key)[0] == 409)
_, extra = call("POST", "/api/v1/keys", key, js={"name": "temp"})
call("DELETE", f"/api/v1/keys/{extra['key']['id']}", key)
check("revoked key stops working", call("GET", "/api/v1/account", extra["api_key"])[0] == 401)
call("PATCH", f"/admin/v1/accounts/{acct}", admin=True, js={"disabled": True})
check("disabled account is locked out", call("GET", "/api/v1/account", key)[0] == 401)
call("PATCH", f"/admin/v1/accounts/{acct}", admin=True, js={"disabled": False})
check("delete removes result", call("DELETE", f"/api/v1/requests/{sub['request_id']}", key)[0] == 200
      and call("GET", f"/api/v1/convert/{sub['request_id']}", key)[0] == 410)

print("statements")
rows = [("Date", "Description", "Amount", "Balance"), ("04/02/26", "Client payment", "1,500.00", "2,500.00"),
        ("04/09/26", "Office rent", "-900.00", "1,600.00"), ("04/20/26", "=Card settlement", "250.25", "1,850.25")]
lines = [("Account statement", 20, 720), ("Opening balance: 1,000.00", 12, 685), ("Closing balance: 1,850.25", 12, 665)]
for i, r in enumerate(rows):
    lines += [(text, 12, 620 - i * 24, x) for text, x in zip(r, (60, 150, 360, 460))]
code, st = call("POST", "/api/v1/statements", key, files={"file": ("bank.pdf", make_pdf([lines]))})
check("statement accepted", code == 200, st)
path = f"/api/v1/statements/{st['request_id']}"
res, secs = wait(key, "statements", st["request_id"])
check("statement completes", res["status"] == "complete", res.get("error"))
got = [t["amount"] for t in res.get("transactions", [])]
print(f"       {secs:.1f}s -> {got} {res.get('check')}")
check("transactions read", got == ["1500.00", "-900.00", "250.25"], got)
boxes = [t.get("bbox") for t in res["transactions"]]
check("each row has its own box on the page", all(boxes) and all(a[1] < b[1] and a[3] <= b[1] + 2 for a, b in zip(boxes, boxes[1:])), boxes)
check("statement balances", res["check"]["state"] == "balanced", res["check"])
body = {k: res[k] for k in ("opening_balance", "closing_balance", "transactions")}
body["transactions"][1]["amount"] = "-90.00"
code, saved = call("PUT", path, key, js=body)
check("a wrong amount is caught", code == 200 and saved["check"]["state"] == "mismatch" and saved["check"]["difference"] == "-810.00", saved)
check("only that row is flagged", [bool(t.get("issues")) for t in saved["transactions"]] == [False, True, False], saved)
check("edit is marked", saved["transactions"][1]["edited"] and not saved["transactions"][0]["edited"])
body["transactions"][1]["amount"] = "nine"
check("bad amount rejected", call("PUT", path, key, js=body)[0] == 400)
code, back = call("POST", path + "/reset", key, js={})
check("reset restores the reading", code == 200 and back["check"]["state"] == "balanced", back)
code, csv = call("GET", path + "/export?format=csv", key)
check("csv export", code == 200 and b"-900.00" in csv, csv)
check("csv cannot carry formulas", b",=Card" not in csv, csv)
code, xlsx = call("GET", path + "/export?format=xlsx", key)
check("excel export", code == 200 and xlsx[:2] == b"PK")
code, batch = call("GET", "/api/v1/statements/export", key)
check("batch statement export", code == 200 and batch[:2] == b"PK", (code, batch[:200]))
check("other account cannot batch export statements", call("GET", f"/api/v1/statements/export?ids={st['request_id']}", other)[0] == 404)
for method, p in (("GET", path), ("GET", path + "/export"), ("PUT", path), ("POST", path + "/reset")):
    check(f"other account cannot {method} {p.rsplit('/', 1)[1][:6]}", call(method, p, other, js={} if method != "GET" else None)[0] == 404)
_, listed = call("GET", "/api/v1/statements", key)
check("statement listed", [x["check"] for x in listed["statements"]] == ["balanced"], listed)
check("delete removes statement", call("DELETE", f"/api/v1/requests/{st['request_id']}", key)[0] == 200 and call("GET", path, key)[0] == 410)

print("document types")
inv = [("INVOICE", 22, 730), ("Vendor: Northwind Office Supplies", 12, 700), ("Invoice No: INV-20481", 12, 680)]
for i, r in enumerate([("Description", "Qty", "Unit Price", "Amount"), ("A4 paper", "20", "24.00", "480.00"), ("Toner cartridge", "2", "127.75", "255.50")]):
    inv += [(text, 12, 620 - i * 24, x) for text, x in zip(r, (60, 300, 380, 480))]
inv += [("Subtotal", 12, 520, 380), ("735.50", 12, 520, 480), ("Total Due", 12, 496, 380), ("735.50", 12, 496, 480)]
INVOICE_PDF = make_pdf([inv])
_, tl = call("GET", "/api/v1/types", key)
check("four types offered", sorted(t["key"] for t in tl["types"]) == ["invoice", "lab_report", "payslip", "receipt"], tl)
check("unknown type rejected", call("POST", "/api/v1/records", key, form={"type": "passport"}, files={"file": ("a.pdf", PDF)})[0] == 400)
check("type is required", call("POST", "/api/v1/records", key, files={"file": ("a.pdf", PDF)})[0] == 400)
code, rec = call("POST", "/api/v1/records", key, form={"type": "invoice"}, files={"file": ("invoice.pdf", INVOICE_PDF)})
check("record accepted", code == 200, rec)
rpath = f"/api/v1/records/{rec['request_id']}"
res, secs = wait(key, "records", rec["request_id"])
check("record completes", res["status"] == "complete", res.get("error"))
print(f"       {secs:.1f}s -> {json.dumps({k: v for k, v in res.get('data', {}).items() if k != 'items'})} {res.get('check', {}).get('headline')}")
d = res.get("data", {})
check("invoice number read", d.get("invoice_number") == "INV-20481", d)
check("total read", d.get("total") == 735.5, d)
check("line items read", len(d.get("items", [])) == 2 and all(r.get("_id") for r in d["items"]), d.get("items"))
check("each row is placed on the page", all(r["_id"] in res.get("boxes", {}) for r in d.get("items", [])), res.get("boxes"))
check("totals agree", res["check"]["state"] == "ok", res["check"])
d["total"] = 999
code, saved = call("PUT", rpath, key, js={"data": d})
check("a wrong total is caught", code == 200 and saved["check"]["state"] == "mismatch", saved.get("check"))
d["unknown_field"], d["total"] = "x", "lots"
check("mistyped value rejected", call("PUT", rpath, key, js={"data": d})[0] == 400)
code, back = call("POST", rpath + "/reset", key, js={})
check("reset restores the reading", code == 200 and back["data"]["total"] == 735.5 and back["check"]["state"] == "ok", back.get("check"))
code, csv = call("GET", rpath + "/export?format=csv", key)
check("csv has details and rows", code == 200 and b"INV-20481" in csv and b"255.5" in csv, csv)
code, xl = call("GET", rpath + "/export?format=xlsx", key)
check("excel export", code == 200 and xl[:2] == b"PK")
code, batch = call("GET", "/api/v1/records/export?type=invoice", key)
check("batch excel export", code == 200 and batch[:2] == b"PK", (code, batch[:200]))
check("batch export needs a type", call("GET", "/api/v1/records/export", key)[0] == 400)
check("other account cannot batch export these", call("GET", f"/api/v1/records/export?type=invoice&ids={rec['request_id']}", other)[0] == 404)
for method in ("GET", "PUT", "POST"):
    p = rpath + ("/reset" if method == "POST" else "")
    check(f"other account cannot {method} record", call(method, p, other, js={"data": {}} if method != "GET" else None)[0] == 404)
check("statement id is not a record", call("GET", path, key)[0] in (404, 410))
_, lst = call("GET", "/api/v1/records?type=invoice", key)
check("record listed under its type", [x["type"] for x in lst["documents"]] == ["invoice"] and lst["documents"][0]["state"] == "ok", lst)
check("not listed under another type", call("GET", "/api/v1/records?type=payslip", key)[1]["documents"] == [])
check("delete removes record", call("DELETE", f"/api/v1/requests/{rec['request_id']}", key)[0] == 200 and call("GET", rpath, key)[0] == 410)

print("knowledge bases")
code, kb = call("POST", "/api/v1/kbs", key, js={"name": "Policies"})
check("kb created", code == 201 and kb.get("kb_id"), kb)
kpath = f"/api/v1/kbs/{kb.get('kb_id')}"
check("kb needs a name", call("POST", "/api/v1/kbs", key, js={"name": " "})[0] == 400)
check("unknown kb_id rejected", call("POST", "/api/v1/convert", key, form={"kb_id": "nope"}, files={"file": ("a.pdf", PDF)})[0] == 404)
check("other account cannot upload into kb", call("POST", "/api/v1/convert", other, form={"kb_id": kb.get("kb_id")}, files={"file": ("a.pdf", PDF)})[0] == 404)
code, kept = call("POST", "/api/v1/convert", key, form={"kb_id": kb.get("kb_id"), "page_range": "0"}, files={"file": ("policy.pdf", PDF)})
check("upload into kb accepted", code == 200, kept)
res, _ = wait(key, "convert", kept["request_id"])
check("kb document is read", res["status"] == "complete", res.get("error"))
check("kb document does not expire", int(str(res.get("expires_at", "0"))[:4]) > 2100, res.get("expires_at"))
_, got = call("GET", kpath, key)
check("kb lists its document", [x["filename"] for x in got.get("documents", [])] == ["policy.pdf"], got)
code, ch = call("GET", kpath + "/chunks", key)
check("kb has chunks", code == 200 and any("INV-20481" in x["text"] for x in ch["chunks"]), ch)
check("chunks know their document and place", all(x["document"] == "policy.pdf" and x["sources"] and x["sources"][0]["bbox"] for x in ch.get("chunks", [])), ch)
code, one = call("GET", kpath + "/chunks?document_id=" + kept["request_id"], key)
check("chunks of one document come with page sizes", code == 200 and len(one["pages"]) == 1, one)
code, lines = call("GET", kpath + "/chunks?format=jsonl", key)
check("chunks export as jsonl", code == 200 and len(lines) > 0 and all(json.loads(l)["text"] for l in (lines.decode() if isinstance(lines, bytes) else json.dumps(lines)).splitlines()), lines)
check("unknown document_id rejected", call("GET", kpath + "/chunks?document_id=nope", key)[0] == 404)
check("bad max_chars rejected", call("GET", kpath + "/chunks?max_chars=5", key)[0] == 400)
check("other account cannot read chunks", call("GET", kpath + "/chunks", other)[0] == 404)
code, found = call("POST", kpath + "/search", key, js={"query": "Northwind invoice"})
check("kb search finds the document", code == 200 and found["results"] and found["results"][0]["document"] == "policy.pdf" and "Northwind" in found["results"][0]["text"], found)
check("search results point at the page", all(x["sources"] and x["sources"][0]["bbox"] for x in found.get("results", [])), found)
check("empty query rejected", call("POST", kpath + "/search", key, js={"query": "  "})[0] == 400)
check("bad limit rejected", call("POST", kpath + "/search", key, js={"query": "x", "limit": 500})[0] == 400)
check("other account cannot search kb", call("POST", kpath + "/search", other, js={"query": "Northwind"})[0] == 404)
check("other account cannot read kb", call("GET", kpath, other)[0] == 404)
check("other account cannot delete kb", call("DELETE", kpath, other)[0] == 404)
check("other account does not see kb", call("GET", "/api/v1/kbs", other)[1]["knowledge_bases"] == [])
check("delete kb", call("DELETE", kpath, key)[0] == 200)
check("kb is gone", call("GET", kpath, key)[0] == 404)
check("its document is gone", call("GET", f"/api/v1/convert/{kept['request_id']}", key)[0] == 410)

code, page = call("GET", "/")
check("web UI is served", code == 200 and b"Paperlane" in page)

print(f"\n{len(passed)} passed, {len(failed)} failed")
raise SystemExit(1 if failed else 0)
