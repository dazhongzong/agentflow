"""One offline request. Only protocol records may go to stdout."""
import json
import sys

import torch
from transformers import AutoModelForCausalLM, AutoTokenizer, TextStreamer


def emit(**fields):
    print(json.dumps(fields), flush=True)


class Stream(TextStreamer):
    def on_finalized_text(self, text, stream_end=False):
        if text:
            emit(text=text)


torch.set_num_threads(4)
path, input_limit, output_limit = sys.argv[1:]
tokenizer = AutoTokenizer.from_pretrained(path, local_files_only=True)
ids = tokenizer.apply_chat_template(
    json.load(sys.stdin), add_generation_prompt=True, enable_thinking=False,
    tokenize=True, return_dict=False, return_tensors="pt",
)
n = ids.shape[1]
if not 0 < n <= int(input_limit):
    emit(rejected=True)
    sys.exit(0)

model = AutoModelForCausalLM.from_pretrained(
    path, local_files_only=True, use_safetensors=True, dtype=torch.float32,
).eval()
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
