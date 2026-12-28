"""Exercise a loopback BQTrain test server with the official clients."""

import json
import sys
from urllib.parse import urlsplit

import anthropic
import openai

try:
    import httpx2 as httpx
except ImportError:
    import httpx


def run():
    cfg = json.load(sys.stdin)
    base = cfg["base"]
    assert urlsplit(base).hostname == "127.0.0.1"
    model = cfg["model"]
    clients = dict(api_key=cfg["key"], max_retries=0, timeout=10)
    with httpx.Client(trust_env=False) as local:
        responses = openai.OpenAI(base_url=base + "/v1", http_client=local, **clients)
        claude = anthropic.Anthropic(base_url=base, http_client=local, **clients)
        assert responses.models.list().data[0].id == model
        args = dict(model=model, input="simple", store=False)
        one = responses.responses.create(**args)
        assert one.output_text == "你好" and one.status == "completed"
        assert one.usage.input_tokens == 7 and one.usage.output_tokens == 2
        with responses.responses.stream(**args) as stream:
            events = list(stream)
            done = stream.get_final_response()
            assert done.output_text == "你好" and done.status == "completed"
            assert [e.sequence_number for e in events] == list(range(len(events)))
        schema = {
            "type": "object",
            "properties": {"value": {"type": "string"}},
            "required": ["value"],
        }
        tool = dict(type="function", name="lookup", parameters=schema, description="fixture")
        request = dict(model=model, input="tools", tools=[tool], store=False)
        with responses.responses.stream(**request) as stream:
            events = list(stream)
            call = stream.get_final_response().output[0]
        assert call.type == "function_call" and call.name == "lookup"
        assert json.loads(call.arguments) == {"value": "abc"}
        response = responses.responses.create(
            model=model,
            input=[
                {"role": "user", "content": "tools"},
                call,
                {"type": "function_call_output", "call_id": call.call_id, "output": "test value"},
            ],
            tools=[tool],
            store=False,
        )
        assert response.output_text == "followup"
        messages = [{"role": "user", "content": "simple"}]
        assert claude.messages.count_tokens(model=model, messages=messages).input_tokens == 7
        normal = claude.messages.create(model=model, messages=messages, max_tokens=48)
        assert normal.content[0].text == "你好" and normal.stop_reason == "end_turn"
        with claude.messages.stream(model=model, messages=messages, max_tokens=48) as stream:
            assert "".join(stream.text_stream) == "你好"
            assert stream.get_final_message().usage.output_tokens == 2
        tools = [{"name": "lookup", "description": "fixture", "input_schema": schema}]
        with claude.messages.stream(model=model, messages=messages, tools=tools, max_tokens=48) as stream:
            action = stream.get_final_message()
        assert action.stop_reason == "tool_use"
        assert action.content[0].input == {"value": "abc"}
        reply = claude.messages.create(
            model=model,
            tools=tools,
            max_tokens=48,
            messages=messages
            + [
                {"role": "assistant", "content": action.content},
                {
                    "role": "user",
                    "content": [
                        {"type": "tool_result", "tool_use_id": action.content[0].id, "content": "test value"}
                    ],
                },
            ],
        )
        assert reply.content[0].text == "followup"
    print("OpenAI", openai.__version__, "Anthropic", anthropic.__version__, "protocol checks passed")


if __name__ == "__main__":
    run()
