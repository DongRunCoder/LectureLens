import {
  Activity,
  BookOpen,
  Brain,
  ChevronDown,
  ChevronRight,
  Coins,
  FlaskConical,
  GraduationCap,
  Layers,
  Plug,
  Settings,
  Sparkles,
  Wrench,
} from 'lucide-react';
import { useState, type ReactNode } from 'react';
import type { SystemStatus } from '../shared/api';
import { useWorkspace } from '../stores/WorkspaceContext';
import { cn } from '../ui/primitives';

export type AppTab =
  | 'courses'
  | 'review'
  | 'exam'
  | 'tutor'
  | 'study'
  | 'agentops'
  | 'ecosystem'
  | 'usage'
  | 'settings';

export const TAB_LABELS: Record<AppTab, string> = {
  courses: '课程工作区',
  review: '课后精修',
  exam: '考点预测与刷题',
  tutor: 'AI 导师与图谱',
  study: '学习工具箱',
  agentops: 'AgentOps 评测',
  ecosystem: 'MCP 与生态',
  usage: 'API 用量与余额',
  settings: '设置与系统自检',
};

const CORE_ITEMS: Array<{ id: AppTab; label: string; icon: ReactNode }> = [
  { id: 'courses', label: '课程工作区', icon: <BookOpen className="w-4 h-4 shrink-0" /> },
  { id: 'review', label: '课后精修', icon: <Layers className="w-4 h-4 shrink-0" /> },
  { id: 'exam', label: '考点预测与刷题', icon: <GraduationCap className="w-4 h-4 shrink-0" /> },
  { id: 'tutor', label: 'AI 导师与图谱', icon: <Brain className="w-4 h-4 shrink-0" /> },
  { id: 'study', label: '学习工具箱', icon: <Wrench className="w-4 h-4 shrink-0" /> },
];

const LAB_ITEMS: Array<{ id: AppTab; label: string; icon: ReactNode }> = [
  { id: 'agentops', label: 'AgentOps 评测', icon: <Activity className="w-4 h-4 shrink-0" /> },
  { id: 'ecosystem', label: 'MCP 与生态', icon: <Plug className="w-4 h-4 shrink-0" /> },
];

export function Sidebar({
  tab,
  onSelectTab,
  collapsed,
  status,
  reconnecting,
}: {
  tab: AppTab;
  onSelectTab: (tab: AppTab) => void;
  collapsed: boolean;
  status: SystemStatus | null;
  reconnecting: boolean;
}) {
  const { courses, activeCourseId, setActiveCourseId, recordingActive } = useWorkspace();
  const [labExpanded, setLabExpanded] = useState(true);

  const hasOpenCircuit = Boolean(status?.routes_health?.some(r => r.circuit_state === 'open'));
  const healthDotColor = reconnecting
    ? 'bg-amber-500 animate-pulse'
    : !status?.db?.ok
      ? 'bg-red-500'
      : hasOpenCircuit
        ? 'bg-amber-500'
        : 'bg-emerald-500';

  const navBtnClass = (active: boolean) =>
    cn(
      'w-full flex items-center gap-2.5 px-2.5 py-2 rounded-[10px] text-[13px] font-medium border-0 cursor-pointer transition-colors text-left',
      collapsed && 'justify-center px-0',
      active
        ? 'bg-[var(--ll-accent-soft)] text-[var(--ll-accent)]'
        : 'bg-transparent text-[var(--ll-text-secondary)] hover:bg-[var(--ll-surface)]/70 hover:text-[var(--ll-text)]',
    );

  return (
    <aside
      aria-label="主导航"
      className={cn(
        'll-glass shrink-0 border-r border-[var(--ll-border)] flex flex-col justify-between transition-[width] duration-200 select-none overflow-hidden',
        collapsed ? 'w-[64px]' : 'w-[236px]',
      )}
    >
      <div className="p-2.5 space-y-3 overflow-y-auto ll-scrollbar flex-1">
        {!collapsed ? (
          <div className="px-1">
            <div className="flex items-center justify-between mb-1">
              <span className="text-[11px] font-semibold uppercase tracking-wider text-[var(--ll-muted)]">当前课程空间</span>
              {recordingActive ? <span className="text-[10.5px] text-[var(--ll-danger)] font-medium">已锁定</span> : null}
            </div>
            <select
              aria-label="全局切换课程"
              value={activeCourseId}
              disabled={recordingActive || courses.length === 0}
              onChange={e => setActiveCourseId(e.target.value)}
              className="w-full px-2.5 py-1.5 rounded-[9px] text-[12.5px] font-medium bg-[var(--ll-surface)] border border-[var(--ll-border-strong)] text-[var(--ll-text)] truncate cursor-pointer disabled:opacity-60"
            >
              {courses.length === 0 ? (
                <option value="">暂无课程 · 前往新建</option>
              ) : (
                courses.map(c => (
                  <option key={c.id} value={c.id}>
                    {c.code} · {c.title}
                  </option>
                ))
              )}
            </select>
          </div>
        ) : (
          <div className="flex justify-center py-1" title="LectureLens">
            <div className="w-8 h-8 rounded-xl bg-[var(--ll-accent-soft)] text-[var(--ll-accent)] flex items-center justify-center">
              <Sparkles className="w-4 h-4" />
            </div>
          </div>
        )}

        <nav className="space-y-0.5" aria-label="学习主流程">
          {!collapsed ? (
            <p className="px-2.5 pt-1 pb-1 m-0 text-[11px] font-semibold uppercase tracking-wider text-[var(--ll-muted)]">
              学习流程
            </p>
          ) : null}
          {CORE_ITEMS.map(item => (
            <button
              key={item.id}
              type="button"
              title={collapsed ? item.label : undefined}
              onClick={() => onSelectTab(item.id)}
              className={navBtnClass(tab === item.id)}
            >
              {item.icon}
              {!collapsed ? <span className="truncate">{item.label}</span> : null}
              {!collapsed && item.id === 'courses' && recordingActive ? (
                <span className="ml-auto w-2 h-2 rounded-full bg-red-500 animate-pulse" />
              ) : null}
            </button>
          ))}
        </nav>

        <div className="pt-2 border-t border-[var(--ll-border)]">
          {!collapsed ? (
            <button
              type="button"
              onClick={() => setLabExpanded(v => !v)}
              className="w-full flex items-center justify-between px-2.5 py-1 mb-0.5 text-[11px] font-semibold uppercase tracking-wider text-[var(--ll-muted)] hover:text-[var(--ll-text)] bg-transparent border-0 cursor-pointer"
            >
              <span className="flex items-center gap-1.5">
                <FlaskConical className="w-3.5 h-3.5" />
                Agent 实验室
              </span>
              {labExpanded ? <ChevronDown className="w-3.5 h-3.5" /> : <ChevronRight className="w-3.5 h-3.5" />}
            </button>
          ) : null}
          {labExpanded || collapsed ? (
            <div className="space-y-0.5">
              {LAB_ITEMS.map(item => (
                <button
                  key={item.id}
                  type="button"
                  title={collapsed ? item.label : undefined}
                  onClick={() => onSelectTab(item.id)}
                  className={navBtnClass(tab === item.id)}
                >
                  {item.icon}
                  {!collapsed ? <span className="truncate">{item.label}</span> : null}
                </button>
              ))}
            </div>
          ) : null}
        </div>
      </div>

      <div className="p-2.5 border-t border-[var(--ll-border)] space-y-0.5">
        <button
          type="button"
          title={collapsed ? 'API 用量与余额' : undefined}
          onClick={() => onSelectTab('usage')}
          className={navBtnClass(tab === 'usage')}
        >
          <Coins className="w-4 h-4 shrink-0" />
          {!collapsed ? <span className="truncate">API 用量与余额</span> : null}
        </button>
        <button
          type="button"
          title={collapsed ? '设置与系统自检' : undefined}
          onClick={() => onSelectTab('settings')}
          className={navBtnClass(tab === 'settings')}
        >
          <span className="relative flex items-center">
            <Settings className="w-4 h-4 shrink-0" />
            <span className={cn('w-2 h-2 rounded-full absolute -top-0.5 -right-0.5 ring-2 ring-[var(--ll-surface)]', healthDotColor)} />
          </span>
          {!collapsed ? <span className="truncate">设置与系统自检</span> : null}
        </button>
      </div>
    </aside>
  );
}
