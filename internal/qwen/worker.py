"""Offline inference. Only protocol records may go to stdout."""
import json
import sys
import os

import torch
from transformers import AutoModelForCausalLM, AutoTokenizer, TextStreamer


def emit(**fields):
    print(json.dumps(fields), flush=True)


class Stream(TextStreamer):
    def on_finalized_text(self, text, stream_end=False):
        if text:
            emit(text=text)


torch.set_num_threads(4)
device = os.getenv("AF_DEVICE", "cpu")
path, input_limit, output_limit = sys.argv[1:4]
tokenizer = AutoTokenizer.from_pretrained(path, local_files_only=True)


def load_model():
    return AutoModelForCausalLM.from_pretrained(
        path, local_files_only=True, use_safetensors=True, dtype=torch.bfloat16 if device == "cuda" else torch.float32,
    ).to(device).eval()


def generate(messages, model=None):
    ids = tokenizer.apply_chat_template(
        messages, add_generation_prompt=True, enable_thinking=False,
        tokenize=True, return_dict=False, return_tensors="pt",
    )
    n = ids.shape[1]
    if not 0 < n <= int(input_limit):
        emit(rejected=True)
        return
    if model is None:
        model = load_model()
    ids = ids.to(device)
    emit(prompt=n)
    with torch.inference_mode():
        result = model.generate(
            input_ids=ids, attention_mask=torch.ones_like(ids), do_sample=False,
            num_beams=1, max_new_tokens=int(output_limit),
            streamer=Stream(tokenizer, skip_prompt=True, skip_special_tokens=True),
        )
    tokens = result[0, n:]
    eos = model.generation_config.eos_token_id
    stop = tokens[-1].item() in (eos if isinstance(eos, list) else [eos])
    emit(output=len(tokens), finish="stop" if stop else "length")


if sys.argv[4:] == ["resident"]:
    resident = load_model()
    emit(ready=True)
    for line in sys.stdin:
        generate(json.loads(line), resident)
else:
    generate(json.load(sys.stdin))
