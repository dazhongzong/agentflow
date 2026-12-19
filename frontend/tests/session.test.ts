import test from "node:test";
import assert from "node:assert/strict";
import { useApp, startSession, updateSession } from "../src/api";

test("a session change clears secrets and rejects late key and stream updates", () => {
  const a = {
    name: "A",
    credential: "test-A",
    tenant_id: "tenant-A",
    user_id: "user-A",
    expires_at: "",
  };
  const b = {
    ...a,
    name: "B",
    credential: "test-B",
    tenant_id: "tenant-B",
    user_id: "user-B",
  };
  startSession(a);
  const keyInfo = {
    id: "id",
    prefix: "prefix",
    expires_at: "",
    scopes: ["chat:completions"],
    status: "active",
  };
  updateSession(a, { key: "A-key", keyInfo, busy: true });
  assert.equal(useApp.getState().key, "A-key");
  startSession(b);
  const state = useApp.getState();
  assert.equal(state.key, "");
  assert.equal(state.keyInfo, undefined);
  assert.equal(state.busy, false);
  updateSession(b, { key: "B-key", busy: true });
  updateSession(a, { key: "late-A-key", keyInfo, busy: false });
  assert.equal(useApp.getState().key, "B-key");
  assert.equal(useApp.getState().keyInfo, undefined);
  assert.equal(useApp.getState().busy, true);
});
