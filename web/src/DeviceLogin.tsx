import { useRef, useState } from "react";
import type { FormEvent } from "react";
import { api, jsonBody } from "./api";
import type { DeviceApproveResponse } from "./types";

type Action = "approve" | "deny";

export function DeviceLogin() {
  const initialCode = new URLSearchParams(window.location.search).get("code") ?? "";
  const [code, setCode] = useState(initialCode);
  const [pending, setPending] = useState<Action | null>(null);
  const [error, setError] = useState("");
  const [result, setResult] = useState<DeviceApproveResponse | null>(null);
  const inputRef = useRef<HTMLInputElement>(null);

  const submit = async (action: Action) => {
    if (pending) return;
    const value = code.trim();
    if (!value) {
      setError("请输入终端里显示的验证码。");
      inputRef.current?.focus();
      return;
    }
    setError("");
    setPending(action);
    try {
      const response = await api<DeviceApproveResponse>("/auth/device/approve", {
        method: "POST",
        ...jsonBody({ user_code: value, action }),
      });
      setResult(response);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setPending(null);
    }
  };

  const onSubmit = (event: FormEvent) => {
    event.preventDefault();
    void submit("approve");
  };

  if (result) {
    return (
      <div className="device-page">
        <main className="device-card" aria-labelledby="device-title">
          <div className="device-brand">
            <div className="brand-mark" aria-hidden="true">
              S
            </div>
            <div>
              <div className="brand-name">Silphium</div>
              <div className="brand-sub">Gateway</div>
            </div>
          </div>
          <h1 id="device-title">{result.title}</h1>
          <p className="device-message">{result.message}</p>
        </main>
      </div>
    );
  }

  return (
    <div className="device-page">
      <main className="device-card" aria-labelledby="device-title">
        <div className="device-brand">
          <div className="brand-mark" aria-hidden="true">
            S
          </div>
          <div>
            <div className="brand-name">Silphium</div>
            <div className="brand-sub">Gateway</div>
          </div>
        </div>
        <div className="eyebrow">设备登录</div>
        <h1 id="device-title">批准设备登录</h1>
        <p className="device-message">
          请核对终端里显示的验证码，确认后客户端会自动完成登录。
        </p>
        <form className="device-form" onSubmit={onSubmit} noValidate>
          <div className="field">
            <label htmlFor="user-code">验证码</label>
            <input
              id="user-code"
              ref={inputRef}
              className="input mono device-code"
              value={code}
              autoComplete="off"
              autoCapitalize="characters"
              spellCheck={false}
              placeholder="XXXX-XXXX"
              aria-describedby="user-code-hint"
              aria-invalid={error ? true : undefined}
              onChange={(event) => setCode(event.target.value.toUpperCase())}
            />
            <div id="user-code-hint" className="hint">
              输入终端中显示的 8 位验证码，可包含连字符。
            </div>
          </div>
          {error && (
            <div className="form-error" role="alert">
              {error}
            </div>
          )}
          <div className="device-actions">
            <button
              className="btn primary"
              type="submit"
              name="action"
              value="approve"
              disabled={pending !== null}
            >
              {pending === "approve" ? "批准中…" : "批准登录"}
            </button>
            <button
              className="btn ghost"
              type="button"
              name="action"
              value="deny"
              disabled={pending !== null}
              onClick={() => void submit("deny")}
            >
              {pending === "deny" ? "拒绝中…" : "拒绝"}
            </button>
          </div>
        </form>
      </main>
    </div>
  );
}
