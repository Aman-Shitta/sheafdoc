#!/usr/bin/env python3
"""Finds the layout regions of a page image with Docling Heron (Apache-2.0).

POST /detect  body: a PNG   -> {"regions": [{"label", "score", "bbox": [x0, y0, x1, y1]}]}
GET  /health                -> {"ok": true}

Needs torch, transformers and pillow. Settings: LAYOUT_PORT (8091), LAYOUT_MODEL,
LAYOUT_THRESHOLD (0.3). Listens on localhost only.
"""
import io, json, os, threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import torch
from PIL import Image
from transformers import RTDetrImageProcessor, RTDetrV2ForObjectDetection

NAME = os.environ.get("LAYOUT_MODEL", "docling-project/docling-layout-heron")
THRESHOLD = float(os.environ.get("LAYOUT_THRESHOLD", "0.3"))
MAX_BYTES = 64 << 20

# CPU on purpose: the model needs float64, which Apple's MPS lacks, and takes ~0.2s a page.
processor = RTDetrImageProcessor.from_pretrained(NAME)
model = RTDetrV2ForObjectDetection.from_pretrained(NAME).eval()
lock = threading.Lock()


def detect(png):
    image = Image.open(io.BytesIO(png)).convert("RGB")
    with lock, torch.inference_mode():
        out = model(**processor(images=image, return_tensors="pt"))
        found = processor.post_process_object_detection(
            out, target_sizes=torch.tensor([image.size[::-1]]), threshold=THRESHOLD)[0]
    return [{"label": model.config.id2label[int(label)], "score": float(score), "bbox": [int(v) for v in box.tolist()]}
            for score, label, box in zip(found["scores"], found["labels"], found["boxes"])]


class Handler(BaseHTTPRequestHandler):
    def reply(self, status, body):
        data = json.dumps(body).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def do_GET(self):
        self.reply(200, {"ok": True}) if self.path == "/health" else self.reply(404, {})

    def do_POST(self):
        size = int(self.headers.get("Content-Length") or 0)
        if self.path != "/detect" or not 0 < size <= MAX_BYTES:
            return self.reply(400, {"error": "POST a PNG to /detect"})
        try:
            self.reply(200, {"regions": detect(self.rfile.read(size))})
        except Exception as e:
            self.reply(500, {"error": f"{type(e).__name__}: {e}"[:300]})

    def log_message(self, *args):
        pass


if __name__ == "__main__":
    ThreadingHTTPServer(("127.0.0.1", int(os.environ.get("LAYOUT_PORT", "8091"))), Handler).serve_forever()
