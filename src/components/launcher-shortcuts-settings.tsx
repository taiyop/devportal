import { useEffect, useState } from "react";
import { FolderOpen, RefreshCw } from "lucide-react";
import { toast } from "sonner";
import {
  getLauncherShortcutsStatus,
  idleLauncherShortcuts,
  onLauncherShortcutsStatus,
  openLauncherShortcutsDir,
  setLauncherShortcutsEnabled,
  syncLauncherShortcuts,
  type LauncherShortcutsStatus,
} from "@/api";
import { Button } from "@/components/ui/button";
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field";
import { Spinner } from "@/components/ui/spinner";
import { Switch } from "@/components/ui/switch";
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from "@/components/ui/tooltip";
import { asError } from "@/lib/error";

export function LauncherShortcutsPanel({
  appCount,
  preview,
}: {
  appCount: number;
  preview: boolean;
}) {
  const [status, setStatus] = useState<LauncherShortcutsStatus>(() =>
    preview
      ? {
          supported: true,
          enabled: true,
          dir: "/Users/you/Applications/DevPortal Apps",
          count: appCount,
          error: "",
        }
      : idleLauncherShortcuts(),
  );
  const [loaded, setLoaded] = useState(preview);
  const [saving, setSaving] = useState(false);
  const [syncing, setSyncing] = useState(false);

  useEffect(() => {
    if (preview) {
      setStatus((prev) => ({
        ...prev,
        count: prev.enabled ? appCount : 0,
      }));
      setLoaded(true);
      return;
    }

    let active = true;
    void getLauncherShortcutsStatus().then(
      (next) => {
        if (!active) return;
        setStatus(next);
        setLoaded(true);
      },
      (error) => {
        if (!active) return;
        setStatus((prev) => ({
          ...prev,
          error: asError(error) || "ランチャー連携の状態を取得できませんでした",
        }));
        setLoaded(true);
      },
    );

    const unlisten = onLauncherShortcutsStatus((next) => {
      if (active) setStatus(next);
    });

    return () => {
      active = false;
      unlisten();
    };
  }, [preview, appCount]);

  if (loaded && !status.supported) {
    return null;
  }

  async function handleToggle(nextEnabled: boolean) {
    if (saving || syncing) return;
    if (preview) {
      setStatus((prev) => ({
        ...prev,
        enabled: nextEnabled,
        count: nextEnabled ? appCount : 0,
        error: "",
      }));
      toast.success(
        nextEnabled
          ? "ランチャー連携を有効にしました（プレビュー）"
          : "ランチャー連携を無効にしました（プレビュー）",
      );
      return;
    }

    setSaving(true);
    try {
      const next = await setLauncherShortcutsEnabled(nextEnabled);
      setStatus(next);
      toast.success(
        nextEnabled
          ? `${next.count} 件のアプリショートカットを同期しました`
          : "ランチャー用ショートカットを削除しました",
      );
    } catch (error) {
      const message =
        asError(error) || "ランチャー連携の設定を変更できませんでした";
      setStatus((prev) => ({ ...prev, error: message }));
      toast.error(message);
    } finally {
      setSaving(false);
    }
  }

  async function handleSync() {
    if (saving || syncing) return;
    if (preview) {
      setStatus((prev) => ({ ...prev, count: appCount, error: "" }));
      toast.success("ショートカットを再同期しました（プレビュー）");
      return;
    }

    setSyncing(true);
    try {
      const next = await syncLauncherShortcuts();
      setStatus(next);
      toast.success(`${next.count} 件のショートカットを同期しました`);
    } catch (error) {
      const message = asError(error) || "ショートカットを同期できませんでした";
      setStatus((prev) => ({ ...prev, error: message }));
      toast.error(message);
    } finally {
      setSyncing(false);
    }
  }

  async function handleOpenDir() {
    if (preview) {
      toast.info("プレビューではフォルダを開けません");
      return;
    }
    try {
      await openLauncherShortcutsDir();
    } catch (error) {
      toast.error(asError(error) || "フォルダを開けませんでした");
    }
  }

  const busy = saving || syncing || !loaded;

  return (
    <section className="flex flex-col gap-2">
      <h2 className="px-1 text-[13px] font-semibold">ランチャー連携</h2>
      <FieldGroup className="surface settings-group gap-0 p-0">
        <Field className="gap-1.5 px-4 py-3" data-invalid={!!status.error}>
          <div className="flex items-center justify-between gap-3">
            <FieldLabel
              htmlFor="launcher-shortcuts-toggle"
              className="cursor-pointer"
            >
              Alfred / Spotlight から起動する
            </FieldLabel>
            <div className="flex items-center gap-2">
              {saving ? <Spinner /> : null}
              <Switch
                id="launcher-shortcuts-toggle"
                checked={status.enabled}
                disabled={busy}
                onCheckedChange={(checked) => void handleToggle(checked)}
              />
            </div>
          </div>
          <FieldDescription>
            登録中の全アプリを ~/Applications/DevPortal Apps に自動同期します。選ぶと DevPortal 未起動時でも自動で立ち上げてブラウザで開きます。
          </FieldDescription>

          {status.enabled ? (
            <div className="mt-1 flex flex-col gap-1">
              <div className="flex items-center justify-between gap-2">
                <p className="text-[12px] text-muted-foreground tabular-nums">
                  {syncing
                    ? "ショートカットを同期中…"
                    : `${status.count} 件のショートカットを同期済み`}
                </p>
                <div className="flex items-center gap-0.5">
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-xs"
                          aria-label="ショートカットを今すぐ同期"
                          disabled={busy}
                          onClick={() => void handleSync()}
                        />
                      }
                    >
                      <RefreshCw className={syncing ? "animate-spin" : undefined} />
                    </TooltipTrigger>
                    <TooltipContent>今すぐ同期</TooltipContent>
                  </Tooltip>
                  <Tooltip>
                    <TooltipTrigger
                      render={
                        <Button
                          type="button"
                          variant="ghost"
                          size="icon-xs"
                          aria-label="保存先フォルダを Finder で開く"
                          disabled={!status.dir}
                          onClick={() => void handleOpenDir()}
                        />
                      }
                    >
                      <FolderOpen />
                    </TooltipTrigger>
                    <TooltipContent>Finder で開く</TooltipContent>
                  </Tooltip>
                </div>
              </div>
              {status.dir ? (
                <p className="font-mono text-[11px] leading-4 break-all text-muted-foreground">
                  {status.dir}
                </p>
              ) : null}
            </div>
          ) : null}

          {status.error ? <FieldError>{status.error}</FieldError> : null}
        </Field>
      </FieldGroup>
    </section>
  );
}
