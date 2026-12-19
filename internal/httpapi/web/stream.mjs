// The gateway writes one JSON data line per event and a final [DONE].
export async function readChat(body,model,onText) {
  const reader = body.pipeThrough(new TextDecoderStream("utf-8",{fatal:true})).getReader();
  let buffer = "", text = "", finish, usage;
  try {
    while (true) {
      const {done,value} = await reader.read();
      if (done) throw Error("连接提前结束，缺少 [DONE]");
      buffer += value;
      // Reads can split UTF-8 and CRLF.
      let boundary;
      while ((boundary = /\r?\n\r?\n/.exec(buffer))) {
        const event = buffer.slice(0,boundary.index);
        buffer = buffer.slice(boundary.index+boundary[0].length);
        if (!event || event.startsWith(":")) continue;
        if (!event.startsWith("data:") || event.length > 65536) throw Error("流事件格式异常");
        const payload = event.slice(5).trim();
        if (payload === "[DONE]") {
          if (!["stop","length"].includes(finish) || !usage ||
              ![usage.prompt_tokens,usage.completion_tokens,usage.total_tokens].every(n=>Number.isSafeInteger(n) && n>=0) ||
              usage.total_tokens<=0 || usage.total_tokens!==usage.prompt_tokens+usage.completion_tokens)
            throw Error("缺少结束原因或用量");
          return {text,finish,usage};
        }
        const frame = JSON.parse(payload);
        if (frame.error) throw Error("推理流异常 · "+frame.error.code);
        if (frame.model !== model || !Array.isArray(frame.choices) || frame.choices.length>1)
          throw Error("响应模型或选项异常");
        const choice = frame.choices[0];
        if (frame.choices.length === 0) {
          if (!frame.usage) throw Error("响应模型或选项异常");
        } else {
          if (!choice?.delta || typeof choice.delta !== "object" || Array.isArray(choice.delta) ||
              (choice.finish_reason != null && typeof choice.finish_reason !== "string"))
            throw Error("响应模型或选项异常");
          if (finish || choice.index !== 0) throw Error("流事件顺序异常");
          const part = choice.delta.content;
          if (part !== undefined) {
            if (typeof part !== "string") throw Error("内容格式异常");
            text += part;
            onText(text);
          }
          if (choice.finish_reason) finish = choice.finish_reason;
        }
        if (frame.usage) {
          if (!finish || usage) throw Error("用量事件顺序异常");
          usage = frame.usage;
        }
      }
      if (buffer.length > 65540) throw Error("流事件过长");
    }
  } finally { await reader.cancel().catch(()=>{}); }
}
