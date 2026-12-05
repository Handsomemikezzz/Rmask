import json
import sys
import traceback
from importlib.metadata import version

import anthropic
import openai


def replay(base, key):
    value = 'SDKvalue"\\\n雪A42'
    arguments = json.dumps({"password": value}, ensure_ascii=True)
    schema = {"type": "object", "properties": {"password": {"type": "string"}}}

    with anthropic.Anthropic(
        api_key=key, base_url=base, max_retries=0, http_client=anthropic.DefaultHttpxClient(trust_env=False)
    ) as client:
        prompt = {
            "model": "claude-sonnet-4-6",
            "max_tokens": 50,
            "messages": [
                {"role": "user", "content": value},
                {"role": "assistant", "content": [{"type": "tool_use", "id": "t1", "name": "write", "input": {"password": value}}]},
                {"role": "user", "content": [{"type": "tool_result", "tool_use_id": "t1", "content": value}]},
            ],
            "tools": [{"name": "write", "input_schema": schema}],
        }
        result = client.messages.create(**prompt)
        assert result.content[0].text == value
        assert result.content[1].input["password"] == value

        with client.messages.stream(**prompt) as stream:
            result = stream.get_final_message()
        assert result.content[0].signature == "signed-fixture"
        assert result.content[1].text == value
        assert result.content[2].input["password"] == value

        prompt["messages"] += [
            {"role": "assistant", "content": [part.model_dump(exclude_none=True) for part in result.content]},
            {"role": "user", "content": [{"type": "tool_result", "tool_use_id": "tool_1", "content": value}]},
        ]
        assert client.messages.create(**prompt).content[0].text == value

    with openai.OpenAI(
        api_key=key, base_url=base + "/v1", max_retries=0, http_client=openai.DefaultHttpxClient(trust_env=False)
    ) as client:
        messages = [
            {"role": "system", "content": value},
            {"role": "assistant", "tool_calls": [{"type": "function", "id": "t1", "function": {"name": "write", "arguments": arguments}}]},
            {"role": "tool", "tool_call_id": "t1", "content": value},
        ]
        result = client.chat.completions.create(model="gpt-4o", messages=messages).choices[0].message
        assert result.content == value
        assert json.loads(result.tool_calls[0].function.arguments)["password"] == value

        content, tool = [], []
        with client.chat.completions.create(model="gpt-4o", messages=messages, stream=True) as stream:
            for event in stream:
                for choice in event.choices:
                    content.append(choice.delta.content or "")
                    for call in choice.delta.tool_calls or []:
                        tool.append(call.function.arguments or "")
        assert "".join(content) == value
        assert json.loads("".join(tool))["password"] == value

        request = {
            "model": "gpt-4o",
            "instructions": value,
            "input": [
                {"type": "function_call", "call_id": "t1", "name": "write", "arguments": arguments},
                {"type": "function_call_output", "call_id": "t1", "output": value},
            ],
        }
        result = client.responses.create(**request)
        assert result.output_text == value
        assert json.loads(result.output[1].arguments)["password"] == value

        with client.responses.stream(**request) as stream:
            result = stream.get_final_response()
        assert result.output_text == value
        assert json.loads(result.output[1].arguments)["password"] == value


if __name__ == "__main__":
    try:
        replay(sys.argv[1], sys.argv[2])
    except Exception as exc:
        print(type(exc).__name__, file=sys.stderr)
        for frame in traceback.extract_tb(exc.__traceback__):
            print(f"{frame.filename}:{frame.lineno} {frame.name}", file=sys.stderr)
        raise SystemExit(1) from None
    print(f"Anthropic SDK {version('anthropic')}, OpenAI SDK {version('openai')}")
