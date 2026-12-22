import * as React from "react";
import {
  Badge,
  Button,
  SettingsCard,
  SettingsRow,
  SettingsRowLabel,
  Spinner,
  toast,
} from "@vantaloom/ui";
import {
  SETTINGS_DIALOG_IDS,
  settingsPagesList,
} from "@vantaloom/plugin-sdk";

function renderRowLabel(title, subtitle) {
  return React.createElement(
    SettingsRowLabel,
    null,
    React.createElement(
      "div",
      { className: "flex flex-col gap-0.5" },
      React.createElement("span", { className: "text-label font-medium text-foreground" }, title),
      subtitle
        ? React.createElement("span", { className: "text-caption text-muted-foreground break-all" }, subtitle)
        : null
    )
  );
}

function SystemTraySettingsPage({ endpoint }) {
  const [state, setState] = React.useState({ loading: true, data: null });

  const reload = React.useCallback(async () => {
    setState((prev) => ({ ...prev, loading: true }));
    try {
      const res = await fetch(`${endpoint}/official.system-tray/api/status`, {
        credentials: "include",
      });
      if (!res.ok) {
        setState({ loading: false, data: null });
        return;
      }
      const json = await res.json();
      setState({ loading: false, data: json });
    } catch {
      setState({ loading: false, data: null });
    }
  }, [endpoint]);

  React.useEffect(() => {
    void reload();
  }, [reload]);

  const runAction = async (action, tip) => {
    try {
      const res = await fetch(`${endpoint}/official.system-tray/api/action`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({ action }),
      });
      if (!res.ok) {
        const body = await res.json().catch(() => null);
        toast.error(body?.error || `执行动作失败 (HTTP ${res.status})`);
        return;
      }
      toast.success(tip);
    } catch (err) {
      toast.error(err instanceof Error ? err.message : String(err));
    }
  };

  return React.createElement(
    "div",
    { className: "flex flex-col gap-5" },
    React.createElement(
      SettingsCard,
      { title: "系统托盘运行状态" },
      React.createElement(
        SettingsRow,
        { className: "min-h-12 py-2.5" },
        renderRowLabel(
          "原生托盘后端",
          state.data?.detail || "内核启动后自动在系统状态栏驻留原生托盘图标，零 CGO 跨平台驱动"
        ),
        React.createElement(
          "div",
          { className: "flex shrink-0 items-center gap-2" },
          state.loading
            ? React.createElement(Spinner, { className: "size-4" })
            : React.createElement(
                Badge,
                { variant: state.data?.registered ? "default" : "secondary" },
                state.data?.registered
                  ? `已驻留 · ${state.data.backend}`
                  : `未连接桌面会话 · ${state.data?.backend || "待机"}`
              ),
          React.createElement(
            Button,
            { size: "sm", variant: "outline", onClick: () => void reload() },
            "刷新"
          )
        )
      ),
      React.createElement(
        SettingsRow,
        { className: "min-h-12 py-2.5" },
        renderRowLabel(
          "快捷操作验证",
          state.data?.rootDir
            ? `便携根目录：${state.data.rootDir}`
            : "可直接触发托盘菜单同款唤醒与目录定位动作"
        ),
        React.createElement(
          "div",
          { className: "flex shrink-0 items-center gap-2" },
          React.createElement(
            Button,
            {
              size: "sm",
              variant: "outline",
              onClick: () => void runAction("folder", "已打开便携存储目录"),
            },
            "打开存储目录"
          ),
          React.createElement(
            Button,
            {
              size: "sm",
              onClick: () => void runAction("open", "已唤醒工作台窗口"),
            },
            "唤醒工作台"
          )
        )
      )
    )
  );
}

export function apply(ctx, rt) {
  const baseEndpoint = (
    rt?.endpoint ||
    ctx.backend?.getConnectionSnapshot?.()?.endpoint ||
    window.location.origin
  ).replace(/\/+$/, "");

  ctx.ui.contribute(settingsPagesList(SETTINGS_DIALOG_IDS.extensions), {
    id: rt?.settingsPageId || "market-plugin:official.system-tray",
    group: "extensions",
    order: 62,
    label: "系统托盘常驻",
    description: "跨平台原生状态栏托盘图标与后台守护快捷控制",
    mode: "scroll",
    render: () => React.createElement(SystemTraySettingsPage, { endpoint: baseEndpoint }),
  });
}

export default { id: "market:official.system-tray", apply };
