import * as Dialog from '@radix-ui/react-dialog';
import { BookOpen, Compass, LockOpen, Search, Sparkles, Subtitles, SunMoon } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTheme } from '../stores/ThemeContext';
import { useWorkspace } from '../stores/WorkspaceContext';
import { TAB_LABELS, type AppTab } from './Sidebar';

interface CommandItem {
  id: string;
  group: string;
  label: string;
  hint?: string;
  run: () => void;
}

export function CommandPalette({
  open,
  onOpenChange,
  onSelectTab,
  onToggleOverlay,
  onOpenOnboarding,
  overlayClickThrough,
  onUnlockOverlay,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onSelectTab: (tab: AppTab) => void;
  onToggleOverlay: () => void;
  onOpenOnboarding: () => void;
  overlayClickThrough: boolean;
  onUnlockOverlay: () => void;
}) {
  const { courses, setActiveCourseId, recordingActive } = useWorkspace();
  const { cycleMode, mode } = useTheme();
  const [query, setQuery] = useState('');
  const [activeIndex, setActiveIndex] = useState(0);
  const itemRefs = useRef<Array<HTMLButtonElement | null>>([]);

  useEffect(() => {
    const onKeyDown = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'k') {
        event.preventDefault();
        onOpenChange(!open);
      }
    };
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, [open, onOpenChange]);

  useEffect(() => {
    if (!open) {
      setQuery('');
      setActiveIndex(0);
    }
  }, [open]);

  const items = useMemo<CommandItem[]>(() => {
    const list: CommandItem[] = [];
    for (const [tabId, label] of Object.entries(TAB_LABELS) as Array<[AppTab, string]>) {
      list.push({
        id: `nav:${tabId}`,
        group: '导航跳转',
        label,
        hint: tabId === 'agentops' || tabId === 'ecosystem' ? 'Agent 实验室' : '工作区',
        run: () => onSelectTab(tabId),
      });
    }
    if (!recordingActive) {
      for (const c of courses) {
        list.push({
          id: `course:${c.id}`,
          group: '切换当前课程',
          label: `${c.code} · ${c.title}`,
          hint: c.term || `${c.lecture_count} 课时`,
          run: () => {
            setActiveCourseId(c.id);
            onSelectTab('courses');
          },
        });
      }
    }
    list.push({
      id: 'act:overlay',
      group: '快捷操作',
      label: '开启 / 隐藏悬浮双语字幕条',
      hint: 'Ctrl+Shift+L',
      run: onToggleOverlay,
    });
    if (overlayClickThrough) {
      list.push({
        id: 'act:unlock-overlay',
        group: '快捷操作',
        label: '解除悬浮字幕条点击穿透锁定',
        hint: 'Ctrl+Shift+U',
        run: onUnlockOverlay,
      });
    }
    list.push({
      id: 'act:theme',
      group: '快捷操作',
      label: `切换外观主题（当前：${mode === 'system' ? '跟随系统' : mode === 'dark' ? '深色' : '浅色'}）`,
      hint: '浅色 / 深色 / 系统',
      run: cycleMode,
    });
    list.push({
      id: 'act:onboarding',
      group: '快捷操作',
      label: '重新打开 3 步交互式首启向导',
      hint: '设备自检与模型快速配置',
      run: onOpenOnboarding,
    });
    return list;
  }, [courses, recordingActive, mode, overlayClickThrough, onSelectTab, setActiveCourseId, onToggleOverlay, onUnlockOverlay, cycleMode, onOpenOnboarding]);

  const filtered = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return items;
    return items.filter(it => `${it.group} ${it.label} ${it.hint ?? ''}`.toLowerCase().includes(q));
  }, [items, query]);

  useEffect(() => {
    setActiveIndex(0);
  }, [query]);

  useEffect(() => {
    itemRefs.current[activeIndex]?.scrollIntoView?.({ block: 'nearest' });
  }, [activeIndex]);

  function runItem(item: CommandItem) {
    onOpenChange(false);
    item.run();
  }

  function handleKeyDown(event: React.KeyboardEvent) {
    if (filtered.length === 0) return;
    if (event.key === 'ArrowDown') {
      event.preventDefault();
      setActiveIndex(idx => (idx + 1) % filtered.length);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      setActiveIndex(idx => (idx - 1 + filtered.length) % filtered.length);
    } else if (event.key === 'Enter') {
      event.preventDefault();
      const target = filtered[activeIndex] ?? filtered[0];
      if (target) runItem(target);
    }
  }

  return (
    <Dialog.Root open={open} onOpenChange={onOpenChange}>
      <Dialog.Portal>
        <Dialog.Overlay className="fixed inset-0 z-50 bg-black/35 backdrop-blur-[4px]" />
        <Dialog.Content
          aria-label="全局命令面板"
          onKeyDown={handleKeyDown}
          className="fixed left-1/2 top-[16%] z-50 -translate-x-1/2 w-[calc(100vw-32px)] max-w-[540px] rounded-2xl bg-[var(--ll-surface)] border border-[var(--ll-border-strong)] shadow-[var(--ll-shadow-lg)] overflow-hidden focus:outline-none"
        >
          <Dialog.Title className="sr-only">全局命令面板</Dialog.Title>
          <div className="flex items-center gap-2.5 px-4 py-3 border-b border-[var(--ll-border)]">
            <Search className="w-4 h-4 text-[var(--ll-muted)] shrink-0" />
            <input
              autoFocus
              value={query}
              onChange={e => setQuery(e.target.value)}
              placeholder="输入视图名称、课程代码或快捷指令（↑↓ 选择，Enter 执行）…"
              className="w-full bg-transparent border-0 text-[14px] text-[var(--ll-text)] placeholder:text-[var(--ll-muted)] focus:outline-none focus:shadow-none"
            />
            <kbd className="ll-mono px-1.5 py-0.5 rounded bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] text-[11px] text-[var(--ll-muted)]">
              ESC
            </kbd>
          </div>
          <div role="listbox" aria-label="快捷指令列表" className="max-h-[360px] overflow-y-auto ll-scrollbar p-2 space-y-1">
            {filtered.length === 0 ? (
              <p className="py-8 text-center text-[13px] text-[var(--ll-muted)] m-0">未找到匹配指令</p>
            ) : (
              filtered.map((item, idx) => {
                const selected = idx === activeIndex;
                return (
                  <button
                    key={item.id}
                    ref={el => { itemRefs.current[idx] = el; }}
                    type="button"
                    role="option"
                    aria-selected={selected}
                    onMouseEnter={() => setActiveIndex(idx)}
                    onClick={() => runItem(item)}
                    className={`w-full flex items-center justify-between gap-3 px-3 py-2 rounded-xl text-left border-0 cursor-pointer transition-colors ${
                      selected
                        ? 'bg-[var(--ll-accent-soft)] text-[var(--ll-accent)]'
                        : 'bg-transparent text-[var(--ll-text)] hover:bg-[var(--ll-accent-soft)] hover:text-[var(--ll-accent)]'
                    }`}
                  >
                    <span className="flex items-center gap-2.5 min-w-0">
                      {item.id.startsWith('course:') ? (
                        <BookOpen className="w-3.5 h-3.5 shrink-0 text-[var(--ll-muted)]" />
                      ) : item.id === 'act:overlay' ? (
                        <Subtitles className="w-3.5 h-3.5 shrink-0 text-[var(--ll-muted)]" />
                      ) : item.id === 'act:theme' ? (
                        <SunMoon className="w-3.5 h-3.5 shrink-0 text-[var(--ll-muted)]" />
                      ) : item.id === 'act:unlock-overlay' ? (
                        <LockOpen className="w-3.5 h-3.5 shrink-0 text-[var(--ll-warn)]" />
                      ) : item.id === 'act:onboarding' ? (
                        <Sparkles className="w-3.5 h-3.5 shrink-0 text-[var(--ll-muted)]" />
                      ) : (
                        <Compass className="w-3.5 h-3.5 shrink-0 text-[var(--ll-muted)]" />
                      )}
                      <span className="text-[13px] font-medium truncate">{item.label}</span>
                    </span>
                    <span className="text-[11.5px] text-[var(--ll-muted)] shrink-0">{item.hint ?? item.group}</span>
                  </button>
                );
              })
            )}
          </div>
        </Dialog.Content>
      </Dialog.Portal>
    </Dialog.Root>
  );
}
