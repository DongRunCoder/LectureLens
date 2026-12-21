import {
  Command,
  LockOpen,
  Maximize2,
  Minimize2,
  Minus,
  Moon,
  PanelLeftClose,
  PanelLeftOpen,
  Radio,
  Search,
  Subtitles,
  Sun,
  SunMoon,
  X,
} from 'lucide-react';
import { useEffect, useState } from 'react';
import type { DesktopBridge, OverlayPreferences } from '../shared/desktop';
import { useTheme } from '../stores/ThemeContext';
import { useWorkspace } from '../stores/WorkspaceContext';
import { cn } from '../ui/primitives';

export function TitleBar({
  bridge,
  sidebarCollapsed,
  onToggleSidebar,
  overlayVisible,
  onToggleOverlay,
  overlayPrefs,
  onUnlockOverlay,
  onOpenCommand,
  onJumpRecording,
  currentTabLabel,
}: {
  bridge?: DesktopBridge;
  sidebarCollapsed: boolean;
  onToggleSidebar: () => void;
  overlayVisible: boolean;
  onToggleOverlay: () => void;
  overlayPrefs: OverlayPreferences;
  onUnlockOverlay: () => void;
  onOpenCommand: () => void;
  onJumpRecording: () => void;
  currentTabLabel: string;
}) {
  const { mode, cycleMode } = useTheme();
  const { activeCourse, activeLecture, recordingActive } = useWorkspace();
  const [platform, setPlatform] = useState('win32');
  const [isMaximized, setIsMaximized] = useState(false);

  useEffect(() => {
    let active = true;
    void bridge?.getPlatformInfo?.().then(info => {
      if (!active) return;
      setPlatform(info.platform);
      setIsMaximized(info.isMaximized);
    }).catch(() => undefined);
    const unsub = bridge?.onWindowStateChange?.(st => {
      if (active) setIsMaximized(st.isMaximized);
    });
    return () => {
      active = false;
      unsub?.();
    };
  }, [bridge]);

  const isMac = platform === 'darwin';
  const hasNativeControls = Boolean(bridge?.windowClose);

  return (
    <header
      className={cn(
        'll-drag h-11 shrink-0 flex items-center justify-between gap-3 px-3 border-b border-[var(--ll-border)] bg-[var(--ll-titlebar)] backdrop-blur-xl select-none',
        isMac && 'pl-20',
      )}
    >
      <div className="ll-no-drag flex items-center gap-2 min-w-0">
        <button
          type="button"
          onClick={onToggleSidebar}
          title={sidebarCollapsed ? '展开侧边栏' : '折叠侧边栏'}
          aria-label={sidebarCollapsed ? '展开侧边栏' : '折叠侧边栏'}
          className="p-1.5 rounded-lg text-[var(--ll-text-secondary)] hover:bg-[var(--ll-surface-subtle)] hover:text-[var(--ll-text)] border-0 bg-transparent cursor-pointer"
        >
          {sidebarCollapsed ? <PanelLeftOpen className="w-4 h-4" /> : <PanelLeftClose className="w-4 h-4" />}
        </button>
        <div className="flex items-center gap-1.5 text-[12.5px] min-w-0 truncate">
          <span className="font-semibold text-[var(--ll-text)]">LectureLens</span>
          <span className="text-[var(--ll-muted)]">/</span>
          <span className="text-[var(--ll-text-secondary)] truncate">{currentTabLabel}</span>
          {activeCourse ? (
            <>
              <span className="text-[var(--ll-muted)] hidden sm:inline">·</span>
              <span className="hidden sm:inline text-[var(--ll-muted)] truncate max-w-[220px]">
                {activeLecture ? `${activeCourse.code} / ${activeLecture.title}` : `${activeCourse.code} · ${activeCourse.title}`}
              </span>
            </>
          ) : null}
        </div>
      </div>

      <button
        type="button"
        onClick={onOpenCommand}
        className="ll-no-drag hidden md:flex items-center justify-between gap-3 w-full max-w-[320px] px-3 py-1 rounded-[9px] bg-[var(--ll-surface)]/80 border border-[var(--ll-border)] text-[12px] text-[var(--ll-muted)] hover:border-[var(--ll-border-strong)] hover:text-[var(--ll-text)] transition-colors cursor-pointer"
      >
        <span className="flex items-center gap-1.5 truncate">
          <Search className="w-3.5 h-3.5 shrink-0" />
          <span className="truncate">搜索课程、跳转视图或指令…</span>
        </span>
        <kbd className="ll-mono inline-flex items-center gap-0.5 px-1.5 py-0.5 rounded bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] text-[10.5px] text-[var(--ll-muted)]">
          <Command className="w-2.5 h-2.5" />K
        </kbd>
      </button>

      <div className="ll-no-drag flex items-center gap-1.5 shrink-0">
        {recordingActive ? (
          <button
            type="button"
            onClick={onJumpRecording}
            className="inline-flex items-center gap-1.5 px-2.5 py-1 rounded-full text-[11.5px] font-medium bg-[var(--ll-danger-soft)] text-[var(--ll-danger)] border-0 cursor-pointer hover:opacity-90"
          >
            <Radio className="w-3 h-3 animate-pulse" />
            <span>录音中</span>
          </button>
        ) : null}

        {overlayPrefs.clickThrough ? (
          <button
            type="button"
            onClick={onUnlockOverlay}
            title="解除悬浮字幕条点击穿透锁定（快捷键 Ctrl+Shift+U）"
            className="inline-flex items-center gap-1 px-2.5 py-1 rounded-lg text-[11.5px] font-medium bg-[var(--ll-warn-soft)] text-[var(--ll-warn)] border-0 cursor-pointer hover:opacity-90"
          >
            <LockOpen className="w-3.5 h-3.5" />
            <span>解锁悬浮条</span>
          </button>
        ) : null}

        <button
          type="button"
          onClick={onToggleOverlay}
          disabled={!bridge}
          className={cn(
            'inline-flex items-center gap-1.5 px-2.5 py-1 rounded-lg text-[12px] font-medium border transition-colors cursor-pointer disabled:opacity-50',
            overlayVisible
              ? 'bg-[var(--ll-accent)] text-white border-transparent'
              : 'bg-[var(--ll-surface)] text-[var(--ll-text)] border-[var(--ll-border-strong)] hover:bg-[var(--ll-surface-subtle)]',
          )}
        >
          <Subtitles className="w-3.5 h-3.5" />
          <span>{overlayVisible ? '隐藏悬浮字幕条' : '开启悬浮字幕条'}</span>
        </button>

        <button
          type="button"
          onClick={cycleMode}
          title={`切换主题（当前：${mode === 'system' ? '跟随系统' : mode === 'dark' ? '深色' : '浅色'}）`}
          aria-label="切换浅色或深色主题"
          className="p-1.5 rounded-lg text-[var(--ll-text-secondary)] hover:bg-[var(--ll-surface-subtle)] hover:text-[var(--ll-text)] border-0 bg-transparent cursor-pointer"
        >
          {mode === 'dark' ? <Moon className="w-4 h-4" /> : mode === 'light' ? <Sun className="w-4 h-4" /> : <SunMoon className="w-4 h-4" />}
        </button>

        {!isMac && hasNativeControls ? (
          <div className="flex items-center ml-1 pl-1.5 border-l border-[var(--ll-border)]">
            <button
              type="button"
              aria-label="最小化窗口"
              onClick={() => void bridge?.windowMinimize?.()}
              className="p-1.5 rounded-md text-[var(--ll-text-secondary)] hover:bg-[var(--ll-surface-subtle)] border-0 bg-transparent cursor-pointer"
            >
              <Minus className="w-3.5 h-3.5" />
            </button>
            <button
              type="button"
              aria-label={isMaximized ? '还原窗口' : '最大化窗口'}
              onClick={() => void bridge?.windowToggleMaximize?.()}
              className="p-1.5 rounded-md text-[var(--ll-text-secondary)] hover:bg-[var(--ll-surface-subtle)] border-0 bg-transparent cursor-pointer"
            >
              {isMaximized ? <Minimize2 className="w-3.5 h-3.5" /> : <Maximize2 className="w-3.5 h-3.5" />}
            </button>
            <button
              type="button"
              aria-label="关闭窗口"
              onClick={() => void bridge?.windowClose?.()}
              className="p-1.5 rounded-md text-[var(--ll-text-secondary)] hover:bg-[var(--ll-danger)] hover:text-white border-0 bg-transparent cursor-pointer"
            >
              <X className="w-3.5 h-3.5" />
            </button>
          </div>
        ) : null}
      </div>
    </header>
  );
}
