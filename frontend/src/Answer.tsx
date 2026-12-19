import { memo, isValidElement, type ReactNode } from "react";
import Markdown from "react-markdown";
import { CopyButton } from "./ui";
import { tokens } from "./tokens";

function Code({ children }: { children?: ReactNode }) {
  if (!isValidElement<{ children: string; className?: string }>(children))
    return <pre>{children}</pre>;
  const text = String(children.props.children).replace(/\n$/, "");
  return (
    <div className="code">
      <div className="row">
        {children.props.className?.replace("language-", "") || "代码"}
        <CopyButton text={text} label="复制代码" />
      </div>
      <pre>
        <code>
          {tokens(text).map(({ kind, text }, i) => (
            <span className={kind} key={i}>
              {text}
            </span>
          ))}
        </code>
      </pre>
    </div>
  );
}
// Model-supplied links, images and HTML remain inert.
export const Answer = memo(function Answer({ text }: { text: string }) {
  return (
    <article className="markdown">
      <Markdown
        components={{
          pre: Code,
          a: ({ children }) => <>{children}</>,
          img: ({ alt }) => <>{alt}</>,
        }}
      >
        {text}
      </Markdown>
    </article>
  );
});
