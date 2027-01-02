import { useEffect, useMemo, useRef, useState } from "react";
import type { FormEvent } from "react";
import { api, jsonBody } from "../api";
import {
  BAILIAN_CODING_PLAN_CONSOLE_URL,
  BAILIAN_CONSOLE_URL,
  BAILIAN_TOKEN_PLAN_URL,
  BILLINGS,
  CAPABILITIES,
  VENDORS,
  isBailianCodingPlanURL,
  isBailianTokenPlanKey,
  isBailianTokenPlanURL,
  metaSummary,
  normalizeBilling,
} from "../constants";
import type { ModelMetadata, Provider, ProviderData } from "../types";

interface Props {
  provider: Provider | null;
  /** gateway.bailian_usage_secret_ref from /api/providers; shown as the fallback usage credential. */
  gatewayUsageSecretRef?: string;
  onClose: () => void;
  onSaved: (data: ProviderData, savedName: string, created: boolean) => void;
  onError: (message: string) => void;
}

function cloneMeta(meta?: Record<string, ModelMetadata>): Record<string, ModelMetadata> {
  const out: Record<string, ModelMetadata> = {};
  Object.entries(meta || {}).forEach(([model, value]) => {
    out[model] = {
      ...value,
      capabilities: value.capabilities ? [...value.capabilities] : undefined,
    };
  });
  return out;
}

function cleanModels(list: string[]): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  list.forEach((item) => {
    const model = item.trim();
    if (!model || seen.has(model)) return;
    seen.add(model);
    out.push(model);
  });
  return out;
}

function parseManualModels(raw: string): string[] {
  return cleanModels(raw.split(/[\s,，]+/));
}

function payloadModelMeta(
  models: string[],
  source: Record<string, ModelMetadata>,
): Record<string, ModelMetadata> {
  const out: Record<string, ModelMetadata> = {};
  models.forEach((model) => {
    out[model] = {};
    const meta = source[model];
    if (!meta) return;
    const next: ModelMetadata = {};
    if (meta.billing) next.billing = normalizeBilling(meta.billing);
    if (meta.capabilities?.length) next.capabilities = [...meta.capabilities];
    (["context_window", "quality", "cost", "priority"] as const).forEach((key) => {
      const value = Math.floor(Number(meta[key]) || 0);
      if (value > 0) next[key] = value;
    });
    if (Object.keys(next).length) out[model] = next;
  });
  return out;
}

export function ProviderModal({ provider, gatewayUsageSecretRef, onClose, onSaved, onError }: Props) {
  const editing = provider !== null;
  const [name, setName] = useState(provider?.name ?? "");
  const [apiType, setApiType] = useState(provider?.api_type || "openai");
  const [baseURL, setBaseURL] = useState(provider?.base_url ?? "");
  const [vendor, setVendor] = useState(provider?.vendor || "auto");
  const [billing, setBilling] = useState(normalizeBilling(provider?.billing));
  const [account, setAccount] = useState(provider?.account ?? "");
  const [usageSecretRef, setUsageSecretRef] = useState(provider?.usage_secret_ref ?? "");
  const [apiKey, setApiKey] = useState("");
  const [clearKey, setClearKey] = useState(false);
  const [models, setModels] = useState<string[]>(() => [...(provider?.models || [])]);
  const [options, setOptions] = useState<string[]>(() => [...(provider?.models || [])]);
  const [modelVendors, setModelVendors] = useState<Record<string, string>>(() => ({
    ...(provider?.model_vendors || {}),
  }));
  const [disabledModels, setDisabledModels] = useState<string[]>(() => [
    ...(provider?.disabled_models || []),
  ]);
  const [meta, setMeta] = useState<Record<string, ModelMetadata>>(() =>
    cloneMeta(provider?.model_meta),
  );
  const [pickerOpen, setPickerOpen] = useState(false);
  const [manualModel, setManualModel] = useState("");
  const [modelsStatus, setModelsStatus] = useState({ text: "", error: false });
  const [fetching, setFetching] = useState(false);
  const [saving, setSaving] = useState(false);
  const [formError, setFormError] = useState("");
  const [openMeta, setOpenMeta] = useState<Record<string, boolean>>({});

  const dialogRef = useRef<HTMLDivElement>(null);
  const nameRef = useRef<HTMLInputElement>(null);
  const baseRef = useRef<HTMLInputElement>(null);
  const apiKeyRef = useRef<HTMLInputElement>(null);
  const pickerRef = useRef<HTMLDivElement>(null);
  const previousFocus = useRef<HTMLElement | null>(null);
  const closeRef = useRef(onClose);
  closeRef.current = onClose;
  const fetchSeq = useRef(0);

  useEffect(() => {
    previousFocus.current = document.activeElement as HTMLElement | null;
    document.body.classList.add("modal-open");
    nameRef.current?.focus();
    const onKey = (event: globalThis.KeyboardEvent) => {
      if (event.key === "Escape") {
        event.preventDefault();
        closeRef.current();
        return;
      }
      if (event.key !== "Tab" || !dialogRef.current) return;
      const focusable = dialogRef.current.querySelectorAll<HTMLElement>(
        'button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), a[href], summary',
      );
      if (!focusable.length) return;
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last?.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first?.focus();
      }
    };
    document.addEventListener("keydown", onKey);
    return () => {
      document.removeEventListener("keydown", onKey);
      document.body.classList.remove("modal-open");
      const target = previousFocus.current;
      if (target && document.contains(target)) target.focus();
    };
  }, []);

  useEffect(() => {
    if (!pickerOpen) return;
    const onDocClick = (event: MouseEvent) => {
      if (pickerRef.current && !pickerRef.current.contains(event.target as Node)) {
        setPickerOpen(false);
      }
    };
    document.addEventListener("click", onDocClick);
    return () => document.removeEventListener("click", onDocClick);
  }, [pickerOpen]);

  const codingPlanDetected = useMemo(
    () => isBailianCodingPlanURL(baseURL.trim()),
    [baseURL],
  );
  const tokenPlanDetected = useMemo(
    () =>
      !codingPlanDetected &&
      (isBailianTokenPlanKey(apiKey.trim()) || isBailianTokenPlanURL(baseURL.trim())),
    [apiKey, baseURL, codingPlanDetected],
  );

  useEffect(() => {
    if ((tokenPlanDetected || codingPlanDetected) && !billing) setBilling("postpaid");
  }, [tokenPlanDetected, codingPlanDetected, billing]);

  const setStatus = (text: string, error = false) => setModelsStatus({ text, error });

  const addModels = (incoming: string[]) => {
    if (!incoming.length) return;
    setOptions((prev) => cleanModels([...prev, ...incoming]));
    setModels((prev) => cleanModels([...prev, ...incoming]));
    setStatus("", false);
  };

  const applyTokenPlanDefaults = () => {
    setBaseURL(BAILIAN_TOKEN_PLAN_URL);
    setApiType("openai");
    setVendor((prev) => (prev === "auto" ? "bailian" : prev));
    setBilling((prev) => prev || "postpaid");
  };

  const onApiKeyChange = (value: string) => {
    setApiKey(value);
    if (!isBailianCodingPlanURL(baseURL.trim()) && isBailianTokenPlanKey(value.trim())) {
      if (!baseURL.trim()) {
        applyTokenPlanDefaults();
        setStatus("已识别百炼 Token Plan，填入默认兼容地址", false);
      } else if (!billing) {
        setBilling("postpaid");
      }
    }
  };

  const onBaseURLChange = (value: string) => {
    setBaseURL(value);
    if (isBailianCodingPlanURL(value.trim())) {
      setApiType("openai");
      setVendor((prev) => (prev === "auto" ? "bailian" : prev));
      setBilling((prev) => prev || "postpaid");
    } else if (isBailianTokenPlanURL(value.trim())) {
      setApiType("openai");
      setBilling((prev) => prev || "postpaid");
    }
  };

  const onFillTokenPlan = () => {
    applyTokenPlanDefaults();
    setStatus("已填入百炼 Token Plan 兼容地址", false);
  };

  const fetchModels = async () => {
    if (fetching) return;
    const url = baseURL.trim();
    if (!url) {
      setStatus("请先填写 Base URL", true);
      baseRef.current?.focus();
      return;
    }
    const seq = ++fetchSeq.current;
    setFetching(true);
    setStatus("正在从上游获取模型…", false);
    try {
      const data = await api<{ models?: string[] }>("/api/providers/models", {
        method: "POST",
        ...jsonBody({
          name: editing ? name : "",
          base_url: url,
          api_type: apiType,
          api_key: apiKey.trim(),
        }),
      });
      if (seq !== fetchSeq.current) return;
      const fetched = cleanModels(data?.models || []);
      setOptions((prev) => cleanModels([...fetched, ...prev]));
      if (fetched.length) {
        setStatus(`已获取 ${fetched.length} 个模型，请在下拉中选择`, false);
        setPickerOpen(true);
      } else {
        setStatus("上游没有返回可用模型", true);
      }
    } catch (err) {
      if (seq === fetchSeq.current) {
        setStatus(`获取模型失败：${err instanceof Error ? err.message : String(err)}`, true);
      }
    } finally {
      if (seq === fetchSeq.current) setFetching(false);
    }
  };

  const toggleModel = (model: string, checked: boolean) => {
    if (checked) {
      setModels((prev) => (prev.includes(model) ? prev : [...prev, model]));
    } else {
      setModels((prev) => prev.filter((item) => item !== model));
      setMeta((prev) => {
        const next = { ...prev };
        delete next[model];
        return next;
      });
      setModelVendors((prev) => {
        const next = { ...prev };
        delete next[model];
        return next;
      });
      setDisabledModels((prev) => prev.filter((item) => item !== model));
    }
  };

  const removeModel = (model: string) => {
    setModels((prev) => prev.filter((item) => item !== model));
    setMeta((prev) => {
      const next = { ...prev };
      delete next[model];
      return next;
    });
    setModelVendors((prev) => {
      const next = { ...prev };
      delete next[model];
      return next;
    });
    setDisabledModels((prev) => prev.filter((item) => item !== model));
  };

  const addManual = () => {
    const incoming = parseManualModels(manualModel);
    if (!incoming.length) return;
    addModels(incoming);
    setManualModel("");
  };

  const updateMeta = (model: string, patch: Partial<ModelMetadata>) => {
    setMeta((prev) => ({ ...prev, [model]: { ...(prev[model] || {}), ...patch } }));
  };

  const toggleCapability = (model: string, capability: string, checked: boolean) => {
    setMeta((prev) => {
      const current = prev[model] || {};
      const caps = new Set(current.capabilities || []);
      if (checked) caps.add(capability);
      else caps.delete(capability);
      const next = { ...current, capabilities: caps.size ? CAPABILITIES.map((c) => c.value).filter((c) => caps.has(c)) : undefined };
      return { ...prev, [model]: next };
    });
  };

  const submit = async (event: FormEvent) => {
    event.preventDefault();
    if (saving) return;
    const trimmedName = name.trim();
    const trimmedBase = baseURL.trim();
    if (!trimmedName) {
      setFormError("请填写厂商名称");
      nameRef.current?.focus();
      return;
    }
    if (!trimmedBase) {
      setFormError("请填写 Base URL");
      baseRef.current?.focus();
      return;
    }
    setFormError("");
    const selected = cleanModels(models);
    const modelVendorPayload: Record<string, string> = {};
    selected.forEach((model) => {
      const value = modelVendors[model];
      if (value && value !== vendor) modelVendorPayload[model] = value;
    });
    const disabled = disabledModels.filter((model) => selected.includes(model));
    const payload: Record<string, unknown> = {
      name: trimmedName,
      base_url: trimmedBase,
      api_type: apiType,
      vendor,
      billing,
      account,
      usage_secret_ref: usageSecretRef.trim(),
      disabled: provider?.disabled ?? false,
      disabled_models: disabled,
      model_vendors: modelVendorPayload,
      models: selected,
      model_meta: payloadModelMeta(selected, meta),
    };
    const key = apiKey.trim();
    if (key) payload.api_key = key;
    else if (editing && provider?.has_api_key && clearKey) payload.api_key = "";

    setSaving(true);
    try {
      const data = await api<ProviderData>(
        editing ? `/api/providers/${encodeURIComponent(trimmedName)}` : "/api/providers",
        { method: editing ? "PUT" : "POST", ...jsonBody(payload) },
      );
      onSaved(data, trimmedName, !editing);
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      setFormError(message);
      onError(message);
    } finally {
      setSaving(false);
    }
  };

  const showClearKey = editing && provider?.has_api_key;
  const bailianUsagePlan =
    tokenPlanDetected ||
    codingPlanDetected ||
    Boolean(provider?.token_plan || provider?.coding_plan);
  const ownUsageRef = usageSecretRef.trim();
  const defaultUsageRef = (gatewayUsageSecretRef || "").trim();
  const effectiveUsageRef = ownUsageRef || defaultUsageRef;

  return (
    <div
      className="modal"
      id="modal"
      role="dialog"
      aria-modal="true"
      aria-labelledby="modal-title"
    >
      <div className="modal-backdrop" onClick={onClose} />
      <div className="modal-card" ref={dialogRef}>
        <div className="modal-head">
          <div>
            <h2 id="modal-title">{editing ? "编辑厂商" : "添加厂商"}</h2>
            <p>{editing ? `更新 ${provider?.name} 的配置` : "配置一个显式转发的模型后端"}</p>
          </div>
          <button className="icon-btn" type="button" aria-label="关闭" onClick={onClose}>
            <svg viewBox="0 0 16 16" aria-hidden="true">
              <path d="M3.5 3.5l9 9M12.5 3.5l-9 9" />
            </svg>
          </button>
        </div>
        <form className="form" id="provider-form" noValidate onSubmit={submit}>
          <div className="field">
            <label htmlFor="p-name">名称</label>
            <input
              id="p-name"
              ref={nameRef}
              className="input mono"
              value={name}
              readOnly={editing}
              required
              autoComplete="off"
              placeholder="deepseek"
              onChange={(event) => setName(event.target.value)}
            />
            <div className="hint">
              用于显式路由 <code>&lt;名称&gt;/&lt;模型&gt;</code>，不要包含空格或 <code>/</code>。
            </div>
          </div>
          <div className="row-2">
            <div className="field">
              <label htmlFor="p-api-type">API 类型</label>
              <select
                id="p-api-type"
                className="input"
                value={apiType}
                onChange={(event) => setApiType(event.target.value)}
              >
                <option value="openai">OpenAI 兼容</option>
                <option value="anthropic">Anthropic</option>
              </select>
            </div>
            <div className="field">
              <label htmlFor="p-base-url">Base URL</label>
              <input
                id="p-base-url"
                ref={baseRef}
                className="input mono"
                value={baseURL}
                required
                autoComplete="off"
                placeholder="https://api.deepseek.com/v1"
                onChange={(event) => onBaseURLChange(event.target.value)}
              />
            </div>
          </div>
          {(tokenPlanDetected || codingPlanDetected) && (
            <div className="token-plan-bar" id="token-plan-bar">
              <span>{codingPlanDetected ? "已识别为百炼 Coding Plan" : "已识别为百炼 Token Plan"}</span>
              <div className="token-plan-bar-actions">
                {tokenPlanDetected && baseURL.trim() !== BAILIAN_TOKEN_PLAN_URL && (
                  <button
                    id="token-plan-fill"
                    className="btn small"
                    type="button"
                    onClick={onFillTokenPlan}
                  >
                    填入默认地址
                  </button>
                )}
                <a
                  className="btn small ghost"
                  href={codingPlanDetected ? BAILIAN_CODING_PLAN_CONSOLE_URL : BAILIAN_CONSOLE_URL}
                  target="_blank"
                  rel="noopener noreferrer"
                >
                  打开百炼后台 ↗
                </a>
              </div>
            </div>
          )}
          {bailianUsagePlan && (
            <div className="bailian-usage-guide" id="bailian-usage-guide">
              <div className="bailian-usage-head">
                <strong>百炼用量查询配置</strong>
                <span className={`badge ${effectiveUsageRef ? "good" : "warn"}`}>
                  {effectiveUsageRef
                    ? `已配置（${ownUsageRef ? "本厂商引用" : "网关默认"}）`
                    : "未配置用量凭据"}
                </span>
              </div>
              <div className="hint">
                用量条按下面三步配置；初次添加百炼、或新增另一个百炼账户时都要核对：
              </div>
              <ol className="bailian-usage-steps">
                <li>
                  <strong>账号侧授权（每个阿里云账号一次）</strong>：用该账户的 AK/SK 执行{" "}
                  <code>bl workspace init --yes</code>；缺这一步，用量接口会报{" "}
                  <code>Team.NotAuthorised</code>。
                </li>
                <li>
                  <strong>把 AK/SK 封存进 CMDB</strong>：在终端运行{" "}
                  <code>silphium cmdb secret set &lt;ci-key&gt; aliyun_aksk --kind token</code>
                  ，按提示交互输入两次 <code>AccessKeyId,AccessKeySecret</code>（密钥值不经过页面、聊天或命令行参数）。新增账户请换一个密钥名，如 <code>aliyun_aksk_b</code>。
                </li>
                <li>
                  <strong>配置引用</strong>：单账户可在 <code>~/.silphium/config.toml</code> 的{" "}
                  <code>[gateway]</code> 写{" "}
                  <code>bailian_usage_secret_ref = "cmdb://&lt;ci-key&gt;/aliyun_aksk"</code>
                  ；多个百炼账户则给每个厂商填下方自己的 <code>usage_secret_ref</code>（优先于网关默认，互不影响）。改配置文件后运行{" "}
                  <code>silphium gateway restart</code>。
                </li>
              </ol>
              {effectiveUsageRef && (
                <div className="hint">
                  当前生效：{ownUsageRef ? "本厂商引用" : "网关默认"} <code>{effectiveUsageRef}</code>
                  {ownUsageRef && defaultUsageRef ? (
                    <>
                      （网关默认 <code>{defaultUsageRef}</code> 只用于未单独配置的厂商标）
                    </>
                  ) : null}
                </div>
              )}
            </div>
          )}
          <div className="field">
            <label htmlFor="p-api-key">API Key</label>
            <input
              id="p-api-key"
              ref={apiKeyRef}
              className="input mono"
              type="password"
              value={apiKey}
              autoComplete="off"
              placeholder={editing && provider?.has_api_key ? "留空则保持不变" : "sk-..."}
              onChange={(event) => onApiKeyChange(event.target.value)}
            />
            <div className="hint">可选；Key 只保存在本机配置文件中，不会在页面回显。</div>
            {showClearKey && (
              <div id="clear-key-row" className="check">
                <label>
                  <input
                    id="p-clear-key"
                    type="checkbox"
                    checked={clearKey}
                    onChange={(event) => setClearKey(event.target.checked)}
                  />
                  清除已保存的 Key
                </label>
              </div>
            )}
          </div>
          {bailianUsagePlan && (
            <div className="field">
              <label htmlFor="p-usage-secret-ref">用量密钥引用</label>
              <input
                id="p-usage-secret-ref"
                className="input mono"
                value={usageSecretRef}
                autoComplete="off"
                placeholder="cmdb://<ci-key>/aliyun_aksk"
                onChange={(event) => setUsageSecretRef(event.target.value)}
              />
              <div className="hint">
                只填 CMDB 引用 <code>cmdb://&lt;ci-key&gt;/&lt;name&gt;</code>，不填密钥值。
                {defaultUsageRef ? (
                  <>
                    {" "}留空使用网关默认 <code>{defaultUsageRef}</code>。
                  </>
                ) : (
                  <>
                    {" "}留空使用网关默认（当前未配置{" "}
                    <code>gateway.bailian_usage_secret_ref</code>）。
                  </>
                )}{" "}
                新增百炼账户时填该账户自己的引用。
              </div>
            </div>
          )}
          <div className="row-2">
            <div className="field">
              <label htmlFor="p-vendor">默认厂商</label>
              <select
                id="p-vendor"
                className="input"
                value={vendor}
                onChange={(event) => setVendor(event.target.value)}
              >
                {VENDORS.map((item) => (
                  <option key={item.value} value={item.value}>
                    {item.label}
                  </option>
                ))}
              </select>
              <div className="hint">
                用于统计与计费归类；透明代理网关下请手动指定，或为单个模型单独覆盖。
              </div>
            </div>
            <div className="field">
              <label htmlFor="p-billing">计价类型</label>
              <select
                id="p-billing"
                className="input"
                value={billing}
                onChange={(event) => setBilling(event.target.value)}
              >
                {BILLINGS.map((item) => (
                  <option key={item.value} value={item.value}>
                    {item.label}
                  </option>
                ))}
              </select>
              <div className="hint">
                仅区分 <code>coding_plan</code> 与后付费；旧的 Token Plan / 按量标记统一归为后付费。
              </div>
            </div>
            <div className="field">
              <label htmlFor="p-account">账号归属</label>
              <select
                id="p-account"
                className="input"
                value={account}
                onChange={(event) => setAccount(event.target.value)}
              >
                <option value="">未标注</option>
                <option value="personal">个人账号</option>
                <option value="company">公司账号</option>
              </select>
              <div className="hint">
                用量归属按这个标注汇总进模型页「用量归属」与月度报表；不填归「未标注」。
              </div>
            </div>
          </div>
          <div className="field">
            <div className="field-head">
              <label htmlFor="model-picker-toggle">模型列表</label>
              <button
                id="fetch-models"
                className="btn small"
                type="button"
                disabled={fetching}
                onClick={fetchModels}
              >
                {fetching ? "获取中…" : "获取模型"}
              </button>
            </div>
            <div className="model-picker" id="model-picker" ref={pickerRef}>
              <button
                id="model-picker-toggle"
                className="input mono model-picker-toggle"
                type="button"
                aria-label="选择模型"
                aria-haspopup="true"
                aria-expanded={pickerOpen}
                aria-controls="model-picker-menu"
                onClick={() => setPickerOpen((open) => !open)}
              >
                <span>
                  {models.length ? `已选择 ${models.length} 个模型` : "选择模型"}
                </span>
                <span className="model-picker-caret" aria-hidden="true">
                  ▾
                </span>
              </button>
              <div
                id="model-picker-menu"
                className="model-picker-menu"
                hidden={!pickerOpen}
              >
                <div id="model-picker-options" className="model-picker-options">
                  {options.length ? (
                    options.map((model) => (
                      <label className="model-option" key={model}>
                        <input
                          type="checkbox"
                          checked={models.includes(model)}
                          onChange={(event) => toggleModel(model, event.target.checked)}
                        />
                        <span>{model}</span>
                      </label>
                    ))
                  ) : (
                    <div className="hint">请先获取模型或手动添加</div>
                  )}
                </div>
              </div>
            </div>
            <div id="selected-models" className="chips model-chips">
              {models.map((model) => {
                const defaultVendor = vendor || "auto";
                const override = modelVendors[model] || defaultVendor;
                return (
                  <span className="chip model-chip" key={model}>
                    <span className="mono">{model}</span>
                    <select
                      aria-label={`${model} 的厂商`}
                      title="该模型的厂商，覆盖默认厂商"
                      value={override}
                      onChange={(event) => {
                        const next = event.target.value;
                        setModelVendors((prev) => {
                          const copy = { ...prev };
                          if (next === defaultVendor) delete copy[model];
                          else copy[model] = next;
                          return copy;
                        });
                      }}
                    >
                      {VENDORS.map((item) => (
                        <option key={item.value} value={item.value}>
                          {item.label}
                        </option>
                      ))}
                    </select>
                    <button
                      type="button"
                      aria-label={`移除模型 ${model}`}
                      onClick={() => removeModel(model)}
                    >
                      ×
                    </button>
                  </span>
                );
              })}
            </div>
            <div
              id="models-status"
              className={"hint" + (modelsStatus.error ? " model-hint-error" : "")}
              aria-live="polite"
            >
              {modelsStatus.text}
            </div>
            <div className="model-manual">
              <input
                id="p-model-manual"
                className="input mono"
                value={manualModel}
                placeholder="手动添加模型 ID"
                autoComplete="off"
                aria-label="手动添加模型"
                onChange={(event) => setManualModel(event.target.value)}
                onKeyDown={(event) => {
                  if (event.key === "Enter") {
                    event.preventDefault();
                    addManual();
                  }
                }}
              />
              <button
                id="add-model-manual"
                className="btn ghost small"
                type="button"
                onClick={addManual}
              >
                添加
              </button>
            </div>
            <div className="hint">
              点击“获取模型”从上游拉取并多选，也可手动添加。每个模型可单独选择厂商；留空时只能用{" "}
              <code>&lt;名称&gt;/&lt;模型&gt;</code> 指定（唯一厂商时可接受任意模型）。
            </div>
            <div className="model-meta-list" id="model-meta-editor">
              {models.map((model) => {
                const item = meta[model] || {};
                const summary = metaSummary(item) || "未标记";
                const caps = item.capabilities || [];
                const open = openMeta[model] ?? summary !== "未标记";
                return (
                  <details
                    className="model-meta"
                    key={model}
                    open={open}
                    onToggle={(event) =>
                      setOpenMeta((prev) => ({
                        ...prev,
                        [model]: (event.currentTarget as HTMLDetailsElement).open,
                      }))
                    }
                  >
                    <summary>
                      <span className="mono">{model}</span>
                      <span className="muted meta-summary">{summary}</span>
                    </summary>
                    <div className="model-meta-body">
                      <div className="model-meta-grid">
                        <div className="field">
                          <label htmlFor={`meta-billing-${model}`}>计价类型</label>
                          <select
                            id={`meta-billing-${model}`}
                            className="input"
                            value={normalizeBilling(item.billing)}
                            onChange={(event) =>
                              updateMeta(model, { billing: event.target.value })
                            }
                          >
                            {BILLINGS.map((billingItem) => (
                              <option key={billingItem.value} value={billingItem.value}>
                                {billingItem.label}
                              </option>
                            ))}
                          </select>
                        </div>
                        <div className="field">
                          <label htmlFor={`meta-context-${model}`}>上下文窗口</label>
                          <input
                            id={`meta-context-${model}`}
                            className="input mono"
                            type="number"
                            min={0}
                            step={1024}
                            placeholder="例如 128000"
                            value={item.context_window || ""}
                            onChange={(event) =>
                              updateMeta(model, { context_window: Number(event.target.value) || 0 })
                            }
                          />
                        </div>
                        <div className="field">
                          <label htmlFor={`meta-quality-${model}`}>质量（0-5）</label>
                          <input
                            id={`meta-quality-${model}`}
                            className="input mono"
                            type="number"
                            min={0}
                            max={5}
                            value={item.quality || ""}
                            onChange={(event) =>
                              updateMeta(model, { quality: Number(event.target.value) || 0 })
                            }
                          />
                        </div>
                        <div className="field">
                          <label htmlFor={`meta-cost-${model}`}>成本（0-5）</label>
                          <input
                            id={`meta-cost-${model}`}
                            className="input mono"
                            type="number"
                            min={0}
                            max={5}
                            value={item.cost || ""}
                            onChange={(event) =>
                              updateMeta(model, { cost: Number(event.target.value) || 0 })
                            }
                          />
                        </div>
                        <div className="field">
                          <label htmlFor={`meta-priority-${model}`}>优先级（0-100）</label>
                          <input
                            id={`meta-priority-${model}`}
                            className="input mono"
                            type="number"
                            min={0}
                            max={100}
                            value={item.priority || ""}
                            onChange={(event) =>
                              updateMeta(model, { priority: Number(event.target.value) || 0 })
                            }
                          />
                        </div>
                      </div>
                      <div className="field">
                        <label>能力</label>
                        <div className="chips">
                          {CAPABILITIES.map((cap) => (
                            <label className="check" key={cap.value}>
                              <input
                                type="checkbox"
                                checked={caps.includes(cap.value)}
                                onChange={(event) =>
                                  toggleCapability(model, cap.value, event.target.checked)
                                }
                              />
                              {cap.label}
                            </label>
                          ))}
                        </div>
                      </div>
                    </div>
                  </details>
                );
              })}
            </div>
          </div>
          <div id="form-error" className="form-error" role="alert" hidden={!formError}>
            {formError}
          </div>
          <div className="modal-actions">
            <button className="btn ghost" type="button" onClick={onClose}>
              取消
            </button>
            <button
              className="btn primary"
              type="submit"
              id="provider-save"
              disabled={saving}
            >
              {saving ? "保存中…" : "保存厂商"}
            </button>
          </div>
        </form>
      </div>
    </div>
  );
}
