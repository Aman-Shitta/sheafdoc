#!/usr/bin/env python3
"""Draws the dummy documents in this folder. Every name and figure is made up.

Usage: python3 make.py   (needs Google Chrome; set CHROME to its path elsewhere)
"""
import os, pathlib, subprocess, tempfile

HERE = pathlib.Path(__file__).resolve().parent
CHROME = os.environ.get("CHROME", "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")

CSS = """
*{box-sizing:border-box}body{margin:0;padding:56px 64px;font:17px/1.45 Helvetica,Arial,sans-serif;color:#16181d;background:#fff}
h1{font-size:30px;margin:0}h2{font-size:17px;margin:28px 0 8px;text-transform:uppercase;letter-spacing:.04em}
.head{display:flex;justify-content:space-between;border-bottom:3px solid #16181d;padding-bottom:14px}.muted{color:#5c6370;font-size:15px}
.info{display:grid;grid-template-columns:1fr 1fr;gap:2px 40px;margin-top:18px}.r{text-align:right}
table{width:100%;border-collapse:collapse}th,td{border:1px solid #b9bec7;padding:8px 10px;text-align:left}th{background:#eef0f3}
td.r,th.r{text-align:right;white-space:nowrap}.totals{margin:18px 0 0 auto;width:380px}.totals td{border:0;padding:5px 10px}
.totals tr:last-child td{border-top:2px solid #16181d;font-weight:700;font-size:20px}.foot{margin-top:36px;color:#8a909b;font-size:13px}
"""
FOOT = '<div class="foot">Sample document. All names, numbers and organisations are fictitious.</div>'
money = lambda v: f"{v:,.2f}"


def table(head, rows, right=()):
    cell = lambda tag, i, v: f'<{tag} class="{"r" if i in right else ""}">{v}</{tag}>'
    out = "<tr>" + "".join(cell("th", i, v) for i, v in enumerate(head)) + "</tr>"
    out += "".join("<tr>" + "".join(cell("td", i, v) for i, v in enumerate(r)) + "</tr>" for r in rows)
    return f"<table>{out}</table>"


def totals(rows):
    return '<table class="totals">' + "".join(f'<tr><td>{a}</td><td class="r">{b}</td></tr>' for a, b in rows) + "</table>"


def head(title, sub, right=""):
    return f'<div class="head"><div><h1>{title}</h1><div class="muted">{sub}</div></div><div class="r muted">{right}</div></div>'


def statement():
    opening = 24500.00
    entries = [("01/04/2026", "Client payment - Invoice 1042", 8200.00), ("02/04/2026", "Office rent - April", -3200.00),
               ("03/04/2026", "Card settlement - POS", 1945.60), ("06/04/2026", "Electricity bill", -486.35),
               ("08/04/2026", "Salary transfer - staff", -12400.00), ("09/04/2026", "Client payment - Invoice 1047", 6750.00),
               ("11/04/2026", "Internet and phone", -189.99), ("14/04/2026", "Supplier: Bluebird Paper Co", -1320.50),
               ("16/04/2026", "Card settlement - POS", 2310.25), ("18/04/2026", "Software subscription", -249.00),
               ("21/04/2026", "Client payment - Invoice 1051", 4480.00), ("23/04/2026", "Courier charges", -96.40),
               ("27/04/2026", "Tax instalment", -2750.00), ("30/04/2026", "Bank service charge", -25.00)]
    bal, rows = opening, []
    for d, what, amt in entries:
        bal = round(bal + amt, 2)
        rows.append((d, what, money(-amt) if amt < 0 else "", money(amt) if amt > 0 else "", money(bal)))
    return (head("Northfield Community Bank", "Business current account", "Statement period<br>1 April 2026 to 30 April 2026")
            + '<div class="info"><div>Account holder: Juniper Studio LLP</div><div>Account number: XXXX-XXXX-0042</div>'
            + f"<div>Opening Balance: {money(opening)}</div><div>Closing Balance: {money(bal)}</div></div><h2>Transactions</h2>"
            + table(("Date", "Description", "Withdrawal", "Deposit", "Balance"), rows, (2, 3, 4)) + FOOT)


def lab():
    blood = [("Hemoglobin", "11.4", "g/dL", "13.0 - 17.0", "L"), ("Total WBC Count", "7.8", "10^3/uL", "4.0 - 11.0", ""),
             ("Platelet Count", "268", "10^3/uL", "150 - 410", ""), ("RBC Count", "4.6", "10^6/uL", "4.5 - 5.5", "")]
    chem = [("Glucose Fasting", "126", "mg/dL", "70 - 99", "H"), ("Total Cholesterol", "228", "mg/dL", "< 200", "H"),
            ("HDL Cholesterol", "46", "mg/dL", "> 40", ""), ("Creatinine", "0.9", "mg/dL", "0.7 - 1.3", ""),
            ("SGPT (ALT)", "32", "U/L", "7 - 56", ""), ("TSH", "5.9", "uIU/mL", "0.4 - 4.0", "")]
    cols = ("Test", "Result", "Unit", "Reference Range", "Flag")
    return (head("Lakeside Diagnostics", "Clinical laboratory report", "Report No. LD-2026-0318")
            + '<div class="info"><div>Patient: Alex Morgan</div><div>Patient ID: LD-55102</div><div>Age/Sex: 44 Y / Male</div>'
            + "<div>Referred by: Dr. R. Iyer</div><div>Collected: 14/03/2026</div><div>Reported: 15/03/2026</div></div>"
            + "<h2>Complete Blood Count</h2>" + table(cols, blood, (1,)) + "<h2>Biochemistry</h2>" + table(cols, chem, (1,)) + FOOT)


def invoice():
    items = [("Ergonomic office chair", 6, 189.00), ("Standing desk 140 cm", 3, 415.00), ("27 inch monitor", 4, 268.50),
             ("Monitor arm, dual", 4, 74.90), ("Cable management kit", 10, 12.25), ("Installation (hours)", 5, 45.00)]
    rows = [(n, q, money(p), money(q * p)) for n, q, p in items]
    sub = round(sum(q * p for _, q, p in items), 2)
    discount, tax = 150.00, round((sub - 150.00) * 0.08, 2)
    return (head("INVOICE", "Harbor Office Interiors<br>18 Wharf Road, Port Ellery", "Invoice No: HOI-3187<br>Date: 2026-03-05<br>Due: 2026-04-04")
            + "<h2>Bill to</h2><div>Juniper Studio LLP, 4 Cedar Lane, Port Ellery</div><h2>Items</h2>"
            + table(("Description", "Qty", "Unit Price", "Amount"), rows, (1, 2, 3))
            + totals([("Subtotal", money(sub)), ("Discount", "-" + money(discount)), ("Tax (8%)", money(tax)), ("Total Due", money(sub - discount + tax))]) + FOOT)


def receipt():
    items = [("Flat white", 2, 4.20), ("Almond croissant", 1, 3.80), ("Chicken pesto sandwich", 2, 8.95), ("Sparkling water", 3, 2.10)]
    rows = [(n, q, money(q * p)) for n, q, p in items]
    sub = round(sum(q * p for _, q, p in items), 2)
    tax = round(sub * 0.05, 2)
    return ('<div style="text-align:center"><h1>THE COPPER KETTLE</h1><div class="muted">27 Mill Street, Port Ellery<br>2026-03-12 13:41 &middot; Receipt 0094</div></div><h2>Order</h2>'
            + table(("Item", "Qty", "Amount"), rows, (1, 2))
            + totals([("Subtotal", money(sub)), ("Tax", money(tax)), ("Total", money(sub + tax))]).replace("380px", "100%")
            + '<p>Paid by VISA</p>' + FOOT)


def payslip():
    earn = [("Basic Salary", 4200.00), ("House Rent Allowance", 1680.00), ("Transport Allowance", 250.00), ("Performance Bonus", 600.00)]
    ded = [("Income Tax", 812.00), ("Provident Fund", 504.00), ("Health Insurance", 145.00)]
    g, d = sum(a for _, a in earn), sum(a for _, a in ded)
    t = lambda rows: table(("Description", "Amount"), [(n, money(a)) for n, a in rows], (1,))
    return (head("Bluefin Software Ltd", "Payslip for March 2026", "Pay date: 31/03/2026")
            + '<div class="info"><div>Employee: Sam Rivera</div><div>Employee ID: BF-0217</div><div>Pay period: March 2026</div><div>Department: Engineering</div></div>'
            + "<h2>Earnings</h2>" + t(earn) + totals([("Gross Pay", money(g))])
            + "<h2>Deductions</h2>" + t(ded) + totals([("Total Deductions", money(d))])
            + totals([("Net Pay", money(g - d))]) + FOOT)


DOCS = {"bank-statement": (statement, 1100, 1180), "lab-report": (lab, 1100, 1080), "invoice": (invoice, 1100, 1040),
        "receipt": (receipt, 620, 820), "payslip": (payslip, 1000, 1180)}

for name, (build, w, h) in DOCS.items():
    with tempfile.NamedTemporaryFile("w", suffix=".html", delete=False) as f:
        f.write(f"<!doctype html><meta charset=utf-8><style>{CSS}</style>{build()}")
    subprocess.run([CHROME, "--headless=new", "--disable-gpu", "--hide-scrollbars", f"--window-size={w},{h}",
                    f"--screenshot={HERE / (name + '.png')}", "file://" + f.name], check=True, capture_output=True, timeout=60)
    os.unlink(f.name)
    print(name + ".png")
