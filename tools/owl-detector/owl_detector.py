#!/usr/bin/env python3
"""Owl local YOLO object-detection HTTP worker.

Supports OpenVINO (preferred on Linux/Intel iGPU with persistent CACHE_DIR)
and ONNX Runtime (CoreML/CUDA/CPU fallback) over TCP or Unix domain sockets.
"""

from __future__ import annotations

import argparse
import io
import json
import logging
import os
import signal
import socket
import socketserver
import sys
import threading
import time
import urllib.error
import urllib.parse
import urllib.request
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path
from typing import Any

MAX_BODY_BYTES = 16 * 1024 * 1024
DEFAULT_MODEL_URL = (
    "https://huggingface.co/Kalray/yolov8/resolve/main/yolov8n.onnx"
)
NMS_IOU_THRESHOLD = 0.45

# Standard MS-COCO 80-class index mapping used by YOLOv8/YOLO11 weights.
COCO_NAMES: dict[int, str] = {
    0: "person",
    1: "bicycle",
    2: "car",
    3: "motorcycle",
    4: "airplane",
    5: "bus",
    6: "train",
    7: "truck",
    8: "boat",
    9: "traffic_light",
    10: "fire_hydrant",
    11: "stop_sign",
    12: "parking_meter",
    13: "bench",
    14: "bird",
    15: "cat",
    16: "dog",
    17: "horse",
    18: "sheep",
    19: "cow",
    20: "elephant",
    21: "bear",
    22: "zebra",
    23: "giraffe",
    24: "backpack",
    25: "umbrella",
    26: "handbag",
    27: "tie",
    28: "suitcase",
    29: "frisbee",
    30: "skis",
    31: "snowboard",
    32: "sports_ball",
    33: "kite",
    34: "baseball_bat",
    35: "baseball_glove",
    36: "skateboard",
    37: "surfboard",
    38: "tennis_racket",
    39: "bottle",
    40: "wine_glass",
    41: "cup",
    42: "fork",
    43: "knife",
    44: "spoon",
    45: "bowl",
    46: "banana",
    47: "apple",
    48: "sandwich",
    49: "orange",
    50: "broccoli",
    51: "carrot",
    52: "hot_dog",
    53: "pizza",
    54: "donut",
    55: "cake",
    56: "chair",
    57: "couch",
    58: "potted_plant",
    59: "bed",
    60: "dining_table",
    61: "toilet",
    62: "tv",
    63: "laptop",
    64: "mouse",
    65: "remote",
    66: "keyboard",
    67: "cell_phone",
    68: "microwave",
    69: "oven",
    70: "toaster",
    71: "sink",
    72: "refrigerator",
    73: "book",
    74: "clock",
    75: "vase",
    76: "scissors",
    77: "teddy_bear",
    78: "hair_drier",
    79: "toothbrush",
}

log = logging.getLogger("owl-detector")


def download_model_atomically(dest_path: Path, url: str) -> None:
    """Download a YOLO ONNX model into dest_path using a temporary file."""
    dest_path.parent.mkdir(parents=True, exist_ok=True)
    tmp_path = dest_path.with_name(f"{dest_path.name}.tmp.{os.getpid()}")
    try:
        req = urllib.request.Request(
            url,
            headers={"User-Agent": "owl-detector/1.0"},
        )
        with urllib.request.urlopen(req, timeout=60) as resp:
            if resp.status != 200:
                raise RuntimeError(f"HTTP {resp.status} downloading model")
            with tmp_path.open("wb") as out:
                while True:
                    chunk = resp.read(128 * 1024)
                    if not chunk:
                        break
                    out.write(chunk)
        os.replace(tmp_path, dest_path)
    except Exception:
        try:
            tmp_path.unlink(missing_ok=True)
        except OSError:
            pass
        raise


def letterbox_rgb(image: Any, target_w: int, target_h: int) -> tuple[Any, float, float, float]:
    """Resize PIL RGB image preserving aspect ratio into (target_w, target_h) with gray padding."""
    import numpy as np
    from PIL import Image

    orig_w, orig_h = image.size
    if orig_w <= 0 or orig_h <= 0:
        raise ValueError("image has invalid dimensions")

    scale = min(target_w / orig_w, target_h / orig_h)
    resized_w = max(1, int(round(orig_w * scale)))
    resized_h = max(1, int(round(orig_h * scale)))

    resized = image.resize((resized_w, resized_h), Image.Resampling.BILINEAR)
    pad_x = (target_w - resized_w) / 2.0
    pad_y = (target_h - resized_h) / 2.0

    canvas = Image.new("RGB", (target_w, target_h), (114, 114, 114))
    canvas.paste(resized, (int(pad_x), int(pad_y)))

    arr = np.asarray(canvas, dtype=np.float32) / 255.0
    tensor = np.transpose(arr, (2, 0, 1))[None, :, :, :]
    return np.ascontiguousarray(tensor), scale, float(int(pad_x)), float(int(pad_y))


def compute_iou_vectorized(box: Any, others: Any) -> Any:
    """Compute IoU between one [x1, y1, x2, y2] box and an array of boxes."""
    import numpy as np

    xx1 = np.maximum(box[0], others[:, 0])
    yy1 = np.maximum(box[1], others[:, 1])
    xx2 = np.minimum(box[2], others[:, 2])
    yy2 = np.minimum(box[3], others[:, 3])

    inter_w = np.maximum(0.0, xx2 - xx1)
    inter_h = np.maximum(0.0, yy2 - yy1)
    inter = inter_w * inter_h

    area_a = max(0.0, float((box[2] - box[0]) * (box[3] - box[1])))
    area_b = np.maximum(0.0, (others[:, 2] - others[:, 0]) * (others[:, 3] - others[:, 1]))
    denom = area_a + area_b - inter
    return np.where(denom > 0.0, inter / denom, 0.0)


def postprocess_yolo(
    raw_output: Any,
    orig_w: int,
    orig_h: int,
    scale: float,
    pad_x: float,
    pad_y: float,
    min_conf: float,
    iou_threshold: float = NMS_IOU_THRESHOLD,
) -> list[dict[str, Any]]:
    """Decode YOLOv8/YOLO11 [1, 84, 8400] output into class-aware NMS detections."""
    import numpy as np

    preds = np.asarray(raw_output, dtype=np.float32)
    if preds.ndim == 3:
        preds = preds[0]
    if preds.ndim != 2:
        return []

    # Normalize layout to (num_anchors, 4 + num_classes).
    if preds.shape[0] < preds.shape[1]:
        preds = preds.T

    if preds.shape[1] < 5:
        return []

    boxes_xywh = preds[:, :4]
    class_scores = preds[:, 4:]

    class_ids = np.argmax(class_scores, axis=1)
    confs = class_scores[np.arange(class_scores.shape[0]), class_ids]

    keep_mask = confs >= min_conf
    if not np.any(keep_mask):
        return []

    boxes_xywh = boxes_xywh[keep_mask]
    class_ids = class_ids[keep_mask]
    confs = confs[keep_mask]

    half_w = boxes_xywh[:, 2] * 0.5
    half_h = boxes_xywh[:, 3] * 0.5
    x1 = (boxes_xywh[:, 0] - half_w - pad_x) / scale
    y1 = (boxes_xywh[:, 1] - half_h - pad_y) / scale
    x2 = (boxes_xywh[:, 0] + half_w - pad_x) / scale
    y2 = (boxes_xywh[:, 1] + half_h - pad_y) / scale

    x1 = np.clip(x1, 0.0, float(orig_w)) / float(orig_w)
    y1 = np.clip(y1, 0.0, float(orig_h)) / float(orig_h)
    x2 = np.clip(x2, 0.0, float(orig_w)) / float(orig_w)
    y2 = np.clip(y2, 0.0, float(orig_h)) / float(orig_h)

    boxes = np.stack([x1, y1, x2, y2], axis=1)
    valid = (boxes[:, 2] > boxes[:, 0]) & (boxes[:, 3] > boxes[:, 1])
    if not np.any(valid):
        return []

    boxes = boxes[valid]
    class_ids = class_ids[valid]
    confs = confs[valid]

    results: list[dict[str, Any]] = []
    for cls_id in np.unique(class_ids):
        cls_indices = np.where(class_ids == cls_id)[0]
        cls_boxes = boxes[cls_indices]
        cls_confs = confs[cls_indices]
        order = np.argsort(-cls_confs)

        kept: list[int] = []
        while order.size > 0:
            best = int(order[0])
            kept.append(best)
            if order.size == 1:
                break
            rest = order[1:]
            ious = compute_iou_vectorized(cls_boxes[best], cls_boxes[rest])
            order = rest[ious <= iou_threshold]

        label = COCO_NAMES.get(int(cls_id), f"class_{int(cls_id)}")
        for idx in kept:
            b = cls_boxes[idx]
            results.append(
                {
                    "label": label,
                    "confidence": round(float(cls_confs[idx]), 4),
                    "box": [
                        round(float(b[0]), 5),
                        round(float(b[1]), 5),
                        round(float(b[2]), 5),
                        round(float(b[3]), 5),
                    ],
                }
            )

    results.sort(key=lambda item: item["confidence"], reverse=True)
    return results


class DetectorEngine:
    """Manages model loading, device selection, and thread-safe inference."""

    def __init__(
        self,
        model_path: str,
        cache_dir: str,
        device: str,
        threads: int,
        auto_download: bool,
        model_url: str = "",
    ) -> None:
        self.model_path = model_path
        self.cache_dir = cache_dir
        self.requested_device = (device or "AUTO").upper()
        self.threads = max(1, threads)
        self.auto_download = auto_download
        self.model_url = model_url.strip() or os.environ.get("OWL_MODEL_URL", DEFAULT_MODEL_URL)

        self.ready = False
        self.engine = ""
        self.active_device = ""
        self.device_name = ""
        self.error = ""
        self.input_w = 640
        self.input_h = 640

        self._lock = threading.Lock()
        self._ov_compiled: Any = None
        self._ort_session: Any = None
        self._ort_input_name = ""

        self._initialize()

    def _initialize(self) -> None:
        model_file = Path(self.model_path)
        if not model_file.is_file():
            if self.auto_download:
                url = self.model_url
                try:
                    log.info("Model missing at %s; downloading from %s", model_file, url)
                    download_model_atomically(model_file, url)
                except Exception as exc:
                    log.warning("Auto-download failed: %s", exc)
                    self.error = "model file not found"
                    return
            else:
                self.error = "model file not found"
                return

        errors_seen: list[str] = []
        if self._try_init_openvino(model_file, errors_seen):
            return
        if self._try_init_onnxruntime(model_file, errors_seen):
            return

        self.error = "; ".join(errors_seen) if errors_seen else "no inference engine available"

    def _try_init_openvino(self, model_file: Path, errors_seen: list[str]) -> bool:
        try:
            import openvino as ov  # type: ignore[import-not-found]
        except Exception as exc:
            errors_seen.append(f"openvino unavailable: {exc}")
            return False

        try:
            core = ov.Core()
            if self.cache_dir:
                try:
                    Path(self.cache_dir).mkdir(parents=True, exist_ok=True)
                    core.set_property({"CACHE_DIR": self.cache_dir})
                except Exception as exc:
                    log.warning("Could not set OpenVINO CACHE_DIR %s: %s", self.cache_dir, exc)

            available = list(core.available_devices)
            candidates = self._openvino_device_candidates(available)
            last_exc: Exception | None = None

            for dev in candidates:
                try:
                    props: dict[str, Any] = {}
                    if dev == "CPU":
                        props["INFERENCE_NUM_THREADS"] = str(min(self.threads, 4))
                    compiled = core.compile_model(str(model_file), dev, props)
                    self._ov_compiled = compiled
                    self.engine = "openvino"
                    self.active_device = dev
                    try:
                        self.device_name = str(core.get_property(dev, "FULL_DEVICE_NAME"))
                    except Exception:
                        self.device_name = dev

                    try:
                        shape = compiled.input(0).partial_shape
                        if shape[2].is_static and shape[3].is_static:
                            self.input_h = int(shape[2].get_length())
                            self.input_w = int(shape[3].get_length())
                    except Exception:
                        self.input_h, self.input_w = 640, 640

                    self.ready = True
                    self.error = ""
                    log.info(
                        "OpenVINO ready: device=%s (%s) input=%dx%d",
                        self.active_device,
                        self.device_name,
                        self.input_w,
                        self.input_h,
                    )
                    return True
                except Exception as exc:
                    log.warning("OpenVINO compile failed on %s: %s", dev, exc)
                    last_exc = exc

            errors_seen.append(f"openvino compile failed: {last_exc}")
            return False
        except Exception as exc:
            errors_seen.append(f"openvino init failed: {exc}")
            return False

    def _openvino_device_candidates(self, available: list[str]) -> list[str]:
        has_gpu = any(d == "GPU" or d.startswith("GPU.") for d in available)
        if self.requested_device == "CPU":
            return ["CPU"]
        if self.requested_device == "GPU":
            return ["GPU", "CPU"] if has_gpu else ["GPU"]
        # AUTO: prefer GPU (e.g. Intel HD 630 iGPU FP16) with CPU fallback.
        if has_gpu:
            return ["GPU", "CPU"]
        return ["CPU"]

    def _try_init_onnxruntime(self, model_file: Path, errors_seen: list[str]) -> bool:
        try:
            import onnxruntime as ort  # type: ignore[import-not-found]
        except Exception as exc:
            errors_seen.append(f"onnxruntime unavailable: {exc}")
            return False

        try:
            opts = ort.SessionOptions()
            opts.intra_op_num_threads = max(1, min(self.threads, 4))
            opts.inter_op_num_threads = 1

            avail = set(ort.get_available_providers())
            providers: list[str] = []
            if self.requested_device != "CPU":
                for p in (
                    "CoreMLExecutionProvider",
                    "CUDAExecutionProvider",
                    "DmlExecutionProvider",
                ):
                    if p in avail:
                        providers.append(p)
            if "CPUExecutionProvider" in avail or not providers:
                providers.append("CPUExecutionProvider")

            session = ort.InferenceSession(str(model_file), sess_options=opts, providers=providers)
            active_providers = session.get_providers()
            primary = active_providers[0] if active_providers else "CPUExecutionProvider"

            inp = session.get_inputs()[0]
            self._ort_input_name = inp.name
            if (
                len(inp.shape) == 4
                and isinstance(inp.shape[2], int)
                and isinstance(inp.shape[3], int)
                and inp.shape[2] > 0
                and inp.shape[3] > 0
            ):
                self.input_h = int(inp.shape[2])
                self.input_w = int(inp.shape[3])

            self._ort_session = session
            self.engine = "onnxruntime"
            self.active_device = primary.replace("ExecutionProvider", "").upper()
            self.device_name = primary
            self.ready = True
            self.error = ""
            log.info(
                "ONNX Runtime ready: provider=%s input=%dx%d",
                primary,
                self.input_w,
                self.input_h,
            )
            return True
        except Exception as exc:
            errors_seen.append(f"onnxruntime init failed: {exc}")
            return False

    def health_payload(self) -> dict[str, Any]:
        return {
            "ready": self.ready,
            "engine": self.engine,
            "active_device": self.active_device,
            "device_name": self.device_name,
            "model_path": self.model_path,
            "error": self.error,
        }

    def detect_jpeg(self, raw_jpeg: bytes, min_conf: float) -> dict[str, Any]:
        if not self.ready:
            raise RuntimeError(self.error or "detector is not ready")

        from PIL import Image

        with Image.open(io.BytesIO(raw_jpeg)) as img:
            rgb = img.convert("RGB")
            orig_w, orig_h = rgb.size
            tensor, scale, pad_x, pad_y = letterbox_rgb(rgb, self.input_w, self.input_h)

        t0 = time.perf_counter()
        with self._lock:
            if self._ov_compiled is not None:
                ov_out = self._ov_compiled([tensor])
                raw_out = ov_out[self._ov_compiled.output(0)]
            elif self._ort_session is not None:
                raw_out = self._ort_session.run(None, {self._ort_input_name: tensor})[0]
            else:
                raise RuntimeError("no active inference runtime")
        elapsed_ms = (time.perf_counter() - t0) * 1000.0

        detections = postprocess_yolo(
            raw_out,
            orig_w=orig_w,
            orig_h=orig_h,
            scale=scale,
            pad_x=pad_x,
            pad_y=pad_y,
            min_conf=min_conf,
        )
        return {
            "engine": self.engine,
            "active_device": self.active_device,
            "inference_ms": round(elapsed_ms, 2),
            "detections": detections,
        }


class ThreadingTCPHTTPServer(socketserver.ThreadingMixIn, HTTPServer):
    daemon_threads = True
    allow_reuse_address = True


class ThreadingUnixHTTPServer(socketserver.ThreadingMixIn, HTTPServer):
    daemon_threads = True
    address_family = socket.AF_UNIX

    def server_bind(self) -> None:
        socketserver.TCPServer.server_bind(self)
        self.server_name = "unix"
        self.server_port = 0


def make_handler(engine: DetectorEngine) -> type[BaseHTTPRequestHandler]:
    class Handler(BaseHTTPRequestHandler):
        protocol_version = "HTTP/1.1"

        def log_message(self, format: str, *args: Any) -> None:  # noqa: A002
            log.debug(format, *args)

        def _send_json(self, status: int, payload: dict[str, Any]) -> None:
            body = json.dumps(payload, separators=(",", ":")).encode("utf-8")
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def do_GET(self) -> None:  # noqa: N802
            parsed = urllib.parse.urlsplit(self.path)
            if parsed.path == "/healthz":
                self._send_json(HTTPStatus.OK, engine.health_payload())
                return
            self._send_json(HTTPStatus.NOT_FOUND, {"error": "not found"})

        def do_POST(self) -> None:  # noqa: N802
            parsed = urllib.parse.urlsplit(self.path)
            if parsed.path != "/detect":
                self._send_json(HTTPStatus.NOT_FOUND, {"error": "not found"})
                return

            if not engine.ready:
                self._send_json(
                    HTTPStatus.SERVICE_UNAVAILABLE,
                    {"error": engine.error or "detector not ready"},
                )
                return

            qs = urllib.parse.parse_qs(parsed.query)
            min_conf = 0.50
            if "min_conf" in qs and qs["min_conf"]:
                try:
                    min_conf = max(0.01, min(0.99, float(qs["min_conf"][0])))
                except ValueError:
                    self._send_json(HTTPStatus.BAD_REQUEST, {"error": "invalid min_conf"})
                    return

            try:
                content_length = int(self.headers.get("Content-Length", "0"))
            except ValueError:
                self._send_json(HTTPStatus.BAD_REQUEST, {"error": "invalid Content-Length"})
                return
            if content_length <= 0 or content_length > MAX_BODY_BYTES:
                self._send_json(HTTPStatus.BAD_REQUEST, {"error": "invalid request body size"})
                return

            raw = self.rfile.read(content_length)
            try:
                result = engine.detect_jpeg(raw, min_conf=min_conf)
            except Exception as exc:
                log.warning("Detection request failed: %s", exc)
                self._send_json(HTTPStatus.BAD_REQUEST, {"error": str(exc)})
                return

            self._send_json(HTTPStatus.OK, result)

    return Handler


def parse_args(argv: list[str] | None = None) -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Owl hardware-accelerated YOLO detector worker")
    parser.add_argument(
        "--listen",
        default="127.0.0.1:18090",
        help="Listen address (host:port or unix:///path/to/socket)",
    )
    parser.add_argument(
        "--model",
        default="yolov8n.onnx",
        help="Path to YOLOv8/YOLO11 ONNX model file",
    )
    parser.add_argument(
        "--cache-dir",
        default="/var/lib/owl/model-cache",
        help="Directory for OpenVINO compiled model cache",
    )
    parser.add_argument(
        "--device",
        default="AUTO",
        choices=["AUTO", "GPU", "CPU"],
        help="Preferred inference device (AUTO prefers GPU when available)",
    )
    parser.add_argument(
        "--threads",
        type=int,
        default=4,
        help="CPU inference thread limit",
    )
    parser.add_argument(
        "--auto-download",
        action="store_true",
        help="Attempt to download yolov8n.onnx automatically if missing",
    )
    parser.add_argument(
        "--model-url",
        default=os.environ.get("OWL_MODEL_URL", DEFAULT_MODEL_URL),
        help="Model download URL used with --auto-download (or OWL_MODEL_URL env)",
    )
    return parser.parse_args(argv)


def create_server(listen: str, handler_cls: type[BaseHTTPRequestHandler]) -> tuple[HTTPServer, str | None]:
    if listen.startswith("unix://"):
        sock_path = listen[len("unix://") :]
        if not sock_path:
            raise ValueError("unix:// listen address requires a socket path")
        Path(sock_path).parent.mkdir(parents=True, exist_ok=True)
        try:
            os.unlink(sock_path)
        except FileNotFoundError:
            pass
        return ThreadingUnixHTTPServer(sock_path, handler_cls), sock_path

    host, sep, port_str = listen.rpartition(":")
    if not sep:
        raise ValueError(f"invalid --listen address {listen!r}: expected host:port or unix:///path")
    host = host.strip("[]") or "127.0.0.1"
    port = int(port_str)
    return ThreadingTCPHTTPServer((host, port), handler_cls), None


def main(argv: list[str] | None = None) -> int:
    logging.basicConfig(
        level=logging.INFO,
        format="%(asctime)s %(levelname)s [%(name)s] %(message)s",
    )
    args = parse_args(argv)

    engine = DetectorEngine(
        model_path=args.model,
        cache_dir=args.cache_dir,
        device=args.device,
        threads=args.threads,
        auto_download=args.auto_download,
        model_url=args.model_url,
    )
    if not engine.ready:
        log.warning("Detector starting in not-ready state: %s", engine.error)

    server, unix_path = create_server(args.listen, make_handler(engine))

    def _handle_shutdown(_signum: int, _frame: Any) -> None:
        threading.Thread(target=server.shutdown, daemon=True).start()

    signal.signal(signal.SIGTERM, _handle_shutdown)
    signal.signal(signal.SIGINT, _handle_shutdown)

    log.info("Listening on %s (ready=%s)", args.listen, engine.ready)
    try:
        server.serve_forever(poll_interval=0.25)
    finally:
        server.server_close()
        if unix_path:
            try:
                os.unlink(unix_path)
            except OSError:
                pass
    return 0


if __name__ == "__main__":
    sys.exit(main())
