export function tokens(source: string) {
  const re =
    /(\/\/[^\n]*|#[^\n]*|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'|\b(?:const|let|var|class|async|await|new|if|else|try|catch|for|while|in|of|break|continue|return|true|false|null|function|export|import|from|func|go|package|defer|type|struct|range|def|True|False|None|SELECT|FROM|WHERE)\b|\b\d+(?:\.\d+)?\b)/g;
  return source
    .split(re)
    .map((text, i) => ({
      text,
      kind:
        i % 2 === 0
          ? ""
          : /^(?:\/\/|#)/.test(text)
            ? "comment"
            : /^["']/.test(text)
              ? "literal"
              : /^\d/.test(text)
                ? "number"
                : "keyword",
    }));
}
