"""Private single-model mlx-lm worker. The Go parent owns routing and lifetime."""
import hmac
import json
import math
import os
import secrets
import select
import sys
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

from mlx import core as mx
from mlx_lm import load, stream_generate
from mlx_lm.sample_utils import make_logits_processors, make_sampler

path, alias, limit, port = sys.argv[1:]
secret = os.environ.pop("BQ_MLX_KEY")
model, tokenizer = load(path, trust_remote_code=False, tokenizer_config={"trust_remote_code": False, "local_files_only": True})
template = sys.stdin.read()
if template:
    tokenizer.chat_template = template


def prompt(body):
    messages = body["messages"]
    for item in messages:
        if isinstance(item["content"], list):
            if any(part["type"] != "text" for part in item["content"]):
                raise ValueError("text only")
            item["content"] = "".join(part["text"] for part in item["content"])
    return tokenizer.apply_chat_template(messages, tokenize=False, add_generation_prompt=True,
                                         **(body.get("chat_template_kwargs") or {}))


class Worker(BaseHTTPRequestHandler):
    timeout = 10

    def log_message(self, *args):
        pass

    def authorized(self):
        return hmac.compare_digest(self.headers.get("Authorization", "").encode(),
                                   ("Bearer " + secret).encode())

    def reply(self, value, status=200):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(value).encode())

    def do_GET(self):
        if not self.authorized():
            return self.reply({}, 401)
        if self.path == "/health":
            return self.reply({"status": "ok"})
        if self.path == "/v1/models":
            return self.reply({"data": [{"id": alias}]})
        self.reply({}, 404)

    def event(self, obj):
        self.wfile.write(b"data: " + json.dumps(obj).encode() + b"\n\n")

    def do_POST(self):
        if not self.authorized():
            return self.reply({}, 401)
        self.streaming = False
        try:
            length = int(self.headers["Content-Length"])
            if not 0 < length <= 128 << 20:
                return self.reply({}, 413)
            body = json.loads(self.rfile.read(length))
            if self.path == "/apply-template":
                return self.reply({"prompt": prompt(body)})
            if self.path == "/tokenize":
                return self.reply({"tokens": tokenizer.encode(body["content"], add_special_tokens=False)})
            if self.path != "/v1/chat/completions" or body.get("model") != alias:
                return self.reply({}, 404)
            self.chat(body)
        except (ConnectionError, TimeoutError):
            return
        except Exception:
            error = {"error": {"message": "MLX inference failed. Check text, template and sampling parameters.",
                               "type": "invalid_request_error"}}
            if self.streaming:
                self.event(error)
            else:
                self.reply(error, 400)

    def chat(self, body):
        tokens = tokenizer.encode(prompt(body), add_special_tokens=False)
        remaining = int(limit) - len(tokens)
        maximum = min(remaining, int(body.get("max_tokens", remaining)))
        if maximum < 1:
            return self.reply({"error": {"message": "Context window exhausted",
                                         "code": "context_length_exceeded"}}, 400)
        if body.get("response_format", {}).get("type", "text") != "text" or body.get("tools"):
            return self.reply({"error": {"message": "Only plain text supported"}}, 400)
        if body.get("seed") is not None:
            mx.random.seed(int(body["seed"]))
        sampler = make_sampler(temp=float(body.get("temperature", 0.7)), top_p=body.get("top_p", 1.0),
                               top_k=body.get("top_k", 0), min_p=body.get("min_p", 0.0))
        processors = make_logits_processors(repetition_penalty=body.get("repeat_penalty"),
                                             presence_penalty=body.get("presence_penalty"),
                                             frequency_penalty=body.get("frequency_penalty"))
        stops = body.get("stop") or []
        if isinstance(stops, str):
            stops = [stops]
        tail = max([len(s) - 1 for s in stops] + [0])
        base = dict(id="chatcmpl-" + secrets.token_hex(12), model=alias, created=int(time.time()))
        if body.get("stream"):
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            self.streaming = True
            base["object"] = "chat.completion.chunk"
            self.event(dict(base, choices=[dict(index=0, delta={"role": "assistant"}, finish_reason=None)]))
        # Private chat telemetry only. Sample decode gaps from the first token,
        # but keep mlx-lm's own generation_tps as the final rate.
        timed = self.streaming and body.get("timings_per_token") is True
        first = None
        text = pending = ""
        for r in stream_generate(model, tokenizer, tokens, max_tokens=maximum,
                                 sampler=sampler, logits_processors=processors):
            # The parent closes its upstream socket on cancellation, including non-streaming turns.
            if select.select([self.connection], [], [], 0)[0]:
                return
            if timed:
                now = time.perf_counter()
                if first is None:
                    first, first_count, last = now, r.generation_tokens, now
                elif now - last >= 0.25 and r.generation_tokens > first_count:
                    self.event(dict(type="generation_progress", phase="decode", tokens=r.generation_tokens,
                                    tok_per_s=(r.generation_tokens - first_count) / (now - first)))
                    last = now
            pending += r.text
            match = min((pending.index(s) for s in stops if s in pending), default=-1)
            finish = r.finish_reason
            if match >= 0:
                pending, finish = pending[:match], "stop"
            cut = len(pending) if finish else max(0, len(pending) - tail)
            piece, pending = pending[:cut], pending[cut:]
            if self.streaming:
                if piece or finish:
                    self.event(dict(base, choices=[dict(index=0, delta={"content": piece}, finish_reason=finish)]))
            else:
                text += piece
            if finish:
                break
        usage = dict(prompt_tokens=len(tokens), completion_tokens=r.generation_tokens,
                     total_tokens=len(tokens) + r.generation_tokens)
        if self.streaming:
            if body.get("stream_options", {}).get("include_usage"):
                final = dict(base, choices=[], usage=usage)
                rate = getattr(r, "generation_tps", None)
                if timed and isinstance(rate, (float, int)) and math.isfinite(rate) and rate > 0:
                    ms = 1000 * r.generation_tokens / rate
                    if math.isfinite(ms) and ms > 0:
                        final["timings"] = dict(predicted_n=r.generation_tokens, predicted_ms=ms,
                                                predicted_per_second=rate)
                self.event(final)
            self.wfile.write(b"data: [DONE]\n\n")
        else:
            self.reply(dict(base, object="chat.completion", usage=usage, choices=[
                dict(index=0, message={"role": "assistant", "content": text}, finish_reason=finish)]))


HTTPServer(("127.0.0.1", int(port)), Worker).serve_forever()
