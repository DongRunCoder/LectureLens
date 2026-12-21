import { useCallback, useEffect, useRef, useState } from 'react';
import { AgentOpsView } from './features/agentops/AgentOpsView';
import { CoursesView } from './features/courses/CoursesView';
import { EcosystemView } from './features/ecosystem/EcosystemView';
import { ExamView } from './features/exam/ExamView';
import { ReviewView } from './features/review/ReviewView';
import { SettingsView } from './features/settings/SettingsView';
import { StudyHubView } from './features/study/StudyHubView';
import { TutorGraphView } from './features/tutor/TutorGraphView';
import { UsageView } from './features/usage/UsageView';
import { CommandPalette } from './layout/CommandPalette';
import { OnboardingWizard } from './layout/OnboardingWizard';
import { Sidebar, TAB_LABELS, type AppTab } from './layout/Sidebar';
import { TitleBar } from './layout/TitleBar';
import { fetchSystemStatus, listIncompleteJobs, type JobRecord, type SystemStatus } from './shared/api';
import {
  getDesktopBridge,
  type CoreEndpoint,
  type DesktopBridge,
  type OverlayPreferences,
} from './shared/desktop';
import { ErrorBoundary } from './shared/ErrorBoundary';
import { ThemeProvider } from './stores/ThemeContext';
import { WorkspaceProvider, useWorkspace } from './stores/WorkspaceContext';
import { CitationPreviewSheet } from './ui/CitationPreviewSheet';

function AppInner({ bridge }: { bridge?: DesktopBridge }) {
  const [tab, setTab] = useState<AppTab>('courses');
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [commandOpen, setCommandOpen] = useState(false);
  const [onboardingOpen, setOnboardingOpen] = useState(false);
  const [onboardingDismissed, setOnboardingDismissed] = useState(false);

  const [endpoint, setEndpoint] = useState<CoreEndpoint | null>(null);
  const [reconnecting, setReconnecting] = useState(false);
  const [workspaceVersion, setWorkspaceVersion] = useState(0);
  const [courseListVersion, setCourseListVersion] = useState(0);
  const bootstrapRequest = useRef(0);
  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [incompleteJobs, setIncompleteJobs] = useState<JobRecord[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [overlayVisible, setOverlayVisible] = useState(false);
  const [overlayPrefs, setOverlayPrefs] = useState<OverlayPreferences>({ opacity: 0.92, fontSize: 'md', clickThrough: false });
  const [shortcutEvent, setShortcutEvent] = useState<{ action: string; seq: number } | null>(null);
  const [recordingActive, setRecordingActive] = useState(false);
  const [recordingWarning, setRecordingWarning] = useState<string | null>(null);
  const [backupBusy, setBackupBusy] = useState(false);
  const [backupNotice, setBackupNotice] = useState<{ error: boolean; text: string } | null>(null);

  const loadBootstrap = useCallback(async (knownEndpoint?: CoreEndpoint) => {
    if (!bridge) {
      setLoading(false);
      setError('当前在纯浏览器预览模式，请通过 Electron 桌面端启动以连接 Go Core 与本地钥匙串。');
      return;
    }
    const request = ++bootstrapRequest.current;
    setLoading(true);
    setError(null);
    try {
      const ep = knownEndpoint ?? await bridge.getCoreEndpoint();
      if (request !== bootstrapRequest.current) return;
      setEndpoint(previous => (previous?.token === ep.token ? previous : ep));
      setReconnecting(false);
      const [sys, jobs] = await Promise.all([fetchSystemStatus(ep), listIncompleteJobs(ep).catch(() => [])]);
      if (request === bootstrapRequest.current) {
        setStatus(sys);
        setIncompleteJobs(jobs);
        if (sys.onboarding_needed && !onboardingDismissed) {
          setOnboardingOpen(true);
        }
      }
    } catch (err) {
      if (request === bootstrapRequest.current) {
        setError(err instanceof Error ? err.message : '无法连接到 Go Core 本地服务');
      }
    } finally {
      if (request === bootstrapRequest.current) setLoading(false);
    }
  }, [bridge, onboardingDismissed]);

  useEffect(() => {
    void loadBootstrap();
    if (!bridge) return;
    const unsubCore = bridge.onCoreConnection?.(ep => {
      if (ep) void loadBootstrap(ep);
      else {
        bootstrapRequest.current++;
        setReconnecting(true);
      }
    });
    let seq = 0;
    const unsubShortcut = bridge.onShortcutAction(action => {
      seq += 1;
      setShortcutEvent({ action, seq });
    });
    void bridge.getOverlayPreferences?.().then(p => { if (p) setOverlayPrefs(p); }).catch(() => undefined);
    const unsubOverlayPrefs = bridge.onOverlayPreferencesChange?.(p => setOverlayPrefs(p));
    return () => {
      bootstrapRequest.current++;
      unsubCore?.();
      unsubShortcut();
      unsubOverlayPrefs?.();
    };
  }, [bridge, loadBootstrap]);

  useEffect(() => {
    if (tab !== 'settings' || !endpoint || reconnecting) return;
    let active = true;
    const timer = setInterval(() => {
      void fetchSystemStatus(endpoint).then(sys => {
        if (active) setStatus(previous => (previous ? { ...previous, worker: sys.worker, routes_health: sys.routes_health, local_llm: sys.local_llm } : sys));
      }).catch(() => undefined);
    }, 3000);
    return () => { active = false; clearInterval(timer); };
  }, [endpoint, reconnecting, tab]);

  async function handleToggleOverlay() {
    if (!bridge) return;
    const result = await bridge.toggleOverlay();
    setOverlayVisible(result.visible);
  }

  async function handleUnlockOverlay() {
    if (!bridge?.setOverlayPreferences) return;
    const updated = await bridge.setOverlayPreferences({ clickThrough: false });
    if (updated) setOverlayPrefs(updated);
  }

  async function handleDataBackup(operation: 'backup' | 'restore' | 'restore-previous') {
    if (!bridge || recordingActive || backupBusy) return;
    const run = operation === 'backup' ? bridge.createDataBackup
      : operation === 'restore' ? bridge.restoreDataBackup : bridge.restorePreviousWorkspace;
    if (!run) return;
    setBackupBusy(true);
    setBackupNotice(null);
    try {
      const report = await run();
      if (report) {
        const text = operation === 'backup' ? `备份已保存到 ${report.path}` : '已恢复学习资料。';
        const previous = report.previousPath ? ` 恢复前的数据保存在 ${report.previousPath}。` : '';
        const missing = report.missingFiles ? ` 发现 ${report.missingFiles} 个原有文件引用缺少对应文件。` : '';
        const restart = report.restartError ? ` ${report.restartError}` : '';
        setBackupNotice({ error: !!report.restartError, text: text + previous + missing + restart });
        setShortcutEvent(null);
        if (operation !== 'backup') setWorkspaceVersion(v => v + 1);
        await loadBootstrap();
      }
    } catch (err) {
      setBackupNotice({ error: true, text: err instanceof Error ? err.message : '本地备份操作失败。' });
      await loadBootstrap();
    } finally {
      setBackupBusy(false);
    }
  }

  return (
    <WorkspaceProvider endpoint={endpoint} courseListVersion={courseListVersion} recordingActive={recordingActive}>
      <AppShellContent
        bridge={bridge}
        tab={tab}
        setTab={setTab}
        sidebarCollapsed={sidebarCollapsed}
        setSidebarCollapsed={setSidebarCollapsed}
        commandOpen={commandOpen}
        setCommandOpen={setCommandOpen}
        onboardingOpen={onboardingOpen}
        setOnboardingOpen={open => {
          setOnboardingOpen(open);
          if (!open) setOnboardingDismissed(true);
        }}
        onboardingDismissed={onboardingDismissed}
        setOnboardingDismissed={setOnboardingDismissed}
        endpoint={endpoint}
        reconnecting={reconnecting}
        workspaceVersion={workspaceVersion}
        courseListVersion={courseListVersion}
        setCourseListVersion={setCourseListVersion}
        status={status}
        incompleteJobs={incompleteJobs}
        loading={loading}
        error={error}
        overlayVisible={overlayVisible}
        overlayPrefs={overlayPrefs}
        shortcutEvent={shortcutEvent}
        recordingActive={recordingActive}
        setRecordingActive={setRecordingActive}
        recordingWarning={recordingWarning}
        setRecordingWarning={setRecordingWarning}
        backupBusy={backupBusy}
        backupNotice={backupNotice}
        onToggleOverlay={() => void handleToggleOverlay()}
        onUnlockOverlay={() => void handleUnlockOverlay()}
        onRefresh={() => loadBootstrap()}
        onDataBackup={handleDataBackup}
      />
    </WorkspaceProvider>
  );
}

function AppShellContent(props: {
  bridge?: DesktopBridge;
  tab: AppTab;
  setTab: (tab: AppTab) => void;
  sidebarCollapsed: boolean;
  setSidebarCollapsed: (v: boolean | ((p: boolean) => boolean)) => void;
  commandOpen: boolean;
  setCommandOpen: (v: boolean) => void;
  onboardingOpen: boolean;
  setOnboardingOpen: (v: boolean) => void;
  onboardingDismissed: boolean;
  setOnboardingDismissed: (v: boolean) => void;
  endpoint: CoreEndpoint | null;
  reconnecting: boolean;
  workspaceVersion: number;
  courseListVersion: number;
  setCourseListVersion: (v: number | ((p: number) => number)) => void;
  status: SystemStatus | null;
  incompleteJobs: JobRecord[];
  loading: boolean;
  error: string | null;
  overlayVisible: boolean;
  overlayPrefs: OverlayPreferences;
  shortcutEvent: { action: string; seq: number } | null;
  recordingActive: boolean;
  setRecordingActive: (v: boolean) => void;
  recordingWarning: string | null;
  setRecordingWarning: (v: string | null) => void;
  backupBusy: boolean;
  backupNotice: { error: boolean; text: string } | null;
  onToggleOverlay: () => void;
  onUnlockOverlay: () => void;
  onRefresh: () => Promise<void>;
  onDataBackup: (op: 'backup' | 'restore' | 'restore-previous') => Promise<void>;
}) {
  const { citationPreview, closeCitationPreview } = useWorkspace();
  const { tab, setTab, endpoint, status } = props;

  return (
    <div className="h-screen w-screen flex flex-col overflow-hidden bg-[var(--ll-bg)] text-[var(--ll-text)]">
      <TitleBar
        bridge={props.bridge}
        sidebarCollapsed={props.sidebarCollapsed}
        onToggleSidebar={() => props.setSidebarCollapsed(v => !v)}
        overlayVisible={props.overlayVisible}
        onToggleOverlay={props.onToggleOverlay}
        overlayPrefs={props.overlayPrefs}
        onUnlockOverlay={props.onUnlockOverlay}
        onOpenCommand={() => props.setCommandOpen(true)}
        onJumpRecording={() => setTab('courses')}
        currentTabLabel={TAB_LABELS[tab]}
      />

      <div className="flex-1 flex min-h-0 overflow-hidden">
        <Sidebar
          tab={tab}
          onSelectTab={setTab}
          collapsed={props.sidebarCollapsed}
          status={status}
          reconnecting={props.reconnecting}
        />

        <main className="flex-1 overflow-y-auto ll-scrollbar">
          <div className="max-w-[1320px] mx-auto px-5 py-5 space-y-4">
            {props.error ? <p role="alert" className="banner error">{props.error}</p> : null}
            {props.reconnecting && !props.backupBusy ? (
              <p role="status" className="banner warn">
                正在重新连接 Go Core。{props.recordingActive ? '录音仍会保存到本地。' : '请稍等片刻。'}
              </p>
            ) : null}
            {props.incompleteJobs.length > 0 ? (
              <p role="status" className="banner warn">
                检测到 {props.incompleteJobs.length} 个未完成的后台断点任务（可继续恢复，不会丢失已完成进度）。
              </p>
            ) : null}
            {status?.recovered_lectures ? (
              <p role="status" className="banner info">
                已恢复 {status.recovered_lectures} 节录制中断的课时。已落盘的录音分片可继续转写。
              </p>
            ) : null}

            {!props.onboardingDismissed && status && !status.providers.deepseek && !status.providers.siliconflow && !status.providers.vision && tab !== 'settings' ? (
              <section className="rounded-2xl p-4 bg-[var(--ll-surface)] border border-[var(--ll-border)] shadow-[var(--ll-shadow-sm)] flex flex-wrap items-center justify-between gap-3" aria-label="首启快速配置引导">
                <div>
                  <strong className="text-[14px]">欢迎使用 LectureLens · 30 秒完成首启配置</strong>
                  <p className="mt-1 mb-0 text-[12.5px] text-[var(--ll-muted)]">仅需填入 1 个 DeepSeek 或硅基流动 Key（系统钥匙串加密托管），即可开启实时双语意译、PPT 精修与考点预测；不填也可纯离线使用。</p>
                </div>
                <div className="flex items-center gap-2">
                  <button type="button" className="btn primary" onClick={() => props.setOnboardingOpen(true)}>打开 3 步向导</button>
                  <button type="button" className="btn secondary" onClick={() => setTab('settings')}>去配置 DeepSeek Key →</button>
                  <button type="button" className="btn secondary" onClick={() => props.setOnboardingDismissed(true)}>稍后再说</button>
                </div>
              </section>
            ) : null}

            {(props.recordingActive || props.recordingWarning) && tab !== 'courses' ? (
              <div role="status" className={props.recordingWarning ? 'banner warn' : 'banner info'}>
                {props.recordingWarning ?? '当前课时录音尚未结束。'}{' '}
                <button type="button" className="btn secondary small" onClick={() => setTab('courses')}>返回录音控制</button>
              </div>
            ) : null}

            {endpoint ? (
              <div hidden={tab !== 'courses'}>
                <ErrorBoundary label="课程工作区">
                  <CoursesView
                    key={props.workspaceVersion}
                    endpoint={endpoint}
                    bridge={props.bridge}
                    shortcutEvent={tab === 'courses' || props.recordingActive ? props.shortcutEvent : null}
                    onCaptureLock={props.setRecordingActive}
                    onRecordingWarning={props.setRecordingWarning}
                    courseListVersion={props.courseListVersion}
                  />
                </ErrorBoundary>
              </div>
            ) : null}

            {tab === 'review' && endpoint ? (
              <ErrorBoundary label="课后三栏精修"><ReviewView endpoint={endpoint} /></ErrorBoundary>
            ) : null}
            {tab === 'exam' && endpoint ? (
              <ErrorBoundary label="考点预测与自进化刷题"><ExamView endpoint={endpoint} /></ErrorBoundary>
            ) : null}
            {tab === 'tutor' && endpoint ? (
              <ErrorBoundary label="AI 导师与知识图谱"><TutorGraphView endpoint={endpoint} /></ErrorBoundary>
            ) : null}
            {tab === 'ecosystem' && endpoint ? (
              <ErrorBoundary label="MCP 与学科生态">
                <EcosystemView endpoint={endpoint} onCanvasSync={() => props.setCourseListVersion(v => v + 1)} />
              </ErrorBoundary>
            ) : null}
            {tab === 'agentops' && endpoint ? (
              <ErrorBoundary label="AgentOps 轨迹与评测"><AgentOpsView endpoint={endpoint} /></ErrorBoundary>
            ) : null}
            {tab === 'study' && endpoint ? (
              <ErrorBoundary label="学习工具箱"><StudyHubView endpoint={endpoint} /></ErrorBoundary>
            ) : null}
            {tab === 'usage' && endpoint ? (
              <ErrorBoundary label="API 用量与余额看板"><UsageView endpoint={endpoint} bridge={props.bridge} /></ErrorBoundary>
            ) : null}
            {tab === 'settings' || !endpoint ? (
              <ErrorBoundary label="设置与系统自检">
                <SettingsView
                  endpoint={endpoint}
                  bridge={props.bridge}
                  status={status}
                  loading={props.loading}
                  recordingActive={props.recordingActive}
                  backupBusy={props.backupBusy}
                  backupNotice={props.backupNotice}
                  onRefresh={props.onRefresh}
                  onDataBackup={props.onDataBackup}
                  onOpenOnboarding={() => props.setOnboardingOpen(true)}
                />
              </ErrorBoundary>
            ) : null}
          </div>
        </main>
      </div>

      <CommandPalette
        open={props.commandOpen}
        onOpenChange={props.setCommandOpen}
        onSelectTab={setTab}
        onToggleOverlay={props.onToggleOverlay}
        onOpenOnboarding={() => props.setOnboardingOpen(true)}
        overlayClickThrough={props.overlayPrefs.clickThrough}
        onUnlockOverlay={props.onUnlockOverlay}
      />

      <OnboardingWizard
        open={props.onboardingOpen}
        onOpenChange={props.setOnboardingOpen}
        endpoint={endpoint}
        bridge={props.bridge}
        status={status}
        onCompleted={() => void props.onRefresh()}
      />

      <CitationPreviewSheet
        endpoint={endpoint}
        target={citationPreview}
        onClose={closeCitationPreview}
      />
    </div>
  );
}

export function App({ bridge = getDesktopBridge() }: { bridge?: DesktopBridge }) {
  return (
    <ThemeProvider bridge={bridge}>
      <AppInner bridge={bridge} />
    </ThemeProvider>
  );
}
