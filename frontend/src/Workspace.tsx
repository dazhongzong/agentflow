import type { Billing } from "./api";
import type { History } from "./history";
import { Conversation } from "./Chat";
import { Models, Keys, Ledger, Settings } from "./Personal";
export default function Workspace({
  path,
  history,
  bill,
  choose,
}: {
  path: string;
  history: History;
  bill?: Billing;
  choose: (m: string) => void;
}) {
  return (
    <>
      <Conversation history={history} bill={bill} visible={path === "/"} />
      {path === "/models" && <Models choose={choose} />}
      {path === "/keys" && <Keys />}
      {path === "/billing" && <Ledger />}
      {path === "/settings" && <Settings history={history} />}
    </>
  );
}
