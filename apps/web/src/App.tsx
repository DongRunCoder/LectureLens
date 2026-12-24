import { AlertTriangle, Pause, Play, RefreshCw, Square, WifiOff } from 'lucide-react';
import { useCallback, useEffect, useRef, useState } from 'react';
import { AgentOpsView } from './features/agentops/AgentOpsView';
import { CoursesView } from './features/courses/CoursesView';
import { EcosystemView } from './features/ecosystem/EcosystemView';
import { ExamView } from './features/exam/ExamView';
import { ReviewView } from './features/review/ReviewView';
import { subscribeLiveEvents } from './shared/sse';
import { SettingsView } from './features/settings/SettingsView';
import { StudyHubView } from './features/study/StudyHubView';
import { TutorGraphView } from './features/tutor/TutorGraphView';
import { UsageView } from './features/usage/UsageView';
import { CommandPalette } from './layout/CommandPalette';
import { OnboardingWizard } from './layout/OnboardingWizard';
import { Sidebar, TAB_LABELS, type AppTab } from './layout/Sidebar';
import { TitleBar } from './layout/TitleBar';
import {
  controlJob,
  fetchSystemStatus,
  listIncompleteJobs,
  type JobRecord,
  type SystemStatus,
} from './shared/api';
import {
  getDesktopBridge,
  type CoreEndpoint,
  type DesktopBridge,
  type OverlayPreferences,
  type ShortcutStatus,
} from './shared/desktop';
import { ErrorBoundary } from './shared/ErrorBoundary';
import { JOB_STATE_LABELS, JOB_TYPE_LABELS, labelOf, REASON_LABELS } from './shared/labels';
import { LiveCaptureProvider } from './stores/LiveCaptureContext';
import { ThemeProvider } from './stores/ThemeContext';
import { WorkspaceProvider, useWorkspace } from './stores/WorkspaceContext';
import { CitationPreviewSheet } from './ui/CitationPreviewSheet';
import { Badge, Button, Sheet } from './ui/primitives';

// AUD-19: Views using independent-scroll split-pane viewport locking
const SPLIT_PANE_TABS = new Set<AppTab>(['courses', 'review', 'tutor']);

function AppInner({ bridge }: { bridge?: DesktopBridge }) {
  const [tab, setTab] = useState<AppTab>('courses');
  const [sidebarCollapsed, setSidebarCollapsed] = useState(false);
  const [commandOpen, setCommandOpen] = useState(false);
  const [onboardingOpen, setOnboardingOpen] = useState(false);
  const [onboardingDismissed, setOnboardingDismissed] = useState(false);
  const [jobsDrawerOpen, setJobsDrawerOpen] = useState(false);

  const [endpoint, setEndpoint] = useState<CoreEndpoint | null>(null);
  const [reconnecting, setReconnecting] = useState(false);
  const [workspaceVersion, setWorkspaceVersion] = useState(0);
  const [courseListVersion, setCourseListVersion] = useState(0);
  const bootstrapRequest = useRef(0);
  const [status, setStatus] = useState<SystemStatus | null>(null);
  const [incompleteJobs, setIncompleteJobs] = useState<JobRecord[]>([]);
  const jobRequest = useRef(0);
  const [jobError, setJobError] = useState<string | null>(null);
  const [jobActionBusyId, setJobActionBusyId] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const [overlayVisible, setOverlayVisible] = useState(false);
  const [overlayPrefs, setOverlayPrefs] = useState<OverlayPreferences>({ opacity: 0.92, fontSize: 'md', clickThrough: false });
  const [shortcutEvent, setShortcutEvent] = useState<{ action: string; seq: number } | null>(null);
  const [shortcutStatus, setShortcutStatus] = useState<ShortcutStatus | null>(null);
  const [networkState, setNetworkState] = useState<'online' | 'offline' | 'proxy_updated'>('online');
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
    const jobsRequest = ++jobRequest.current;
    setLoading(true);
    setError(null);
    try {
      const ep = knownEndpoint ?? await bridge.getCoreEndpoint();
      if (request !== bootstrapRequest.current) return;
      setEndpoint(previous => (previous?.token === ep.token ? previous : ep));
      setReconnecting(false);
      const [sys, jobs] = await Promise.all([fetchSystemStatus(ep), listIncompleteJobs(ep).catch(() => null)]);
      if (request === bootstrapRequest.current) {
        setStatus(sys);
        if (jobsRequest === jobRequest.current) {
          if (jobs) setIncompleteJobs(jobs);
          setJobError(jobs ? null : '加载后台任务失败，请刷新重试。');
        }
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

  const refreshIncompleteJobs = useCallback(async () => {
    if (!endpoint) return;
    const request = ++jobRequest.current;
    try {
      const jobs = await listIncompleteJobs(endpoint);
      if (request === jobRequest.current) setIncompleteJobs(jobs);
    } catch (err) {
      if (request === jobRequest.current) setJobError(err instanceof Error ? err.message : '刷新后台任务失败');
    }
  }, [endpoint]);

  useEffect(() => {
    if (!endpoint || reconnecting) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    const refreshSoon = () => {
      if (timer) return;
      timer = setTimeout(() => {
        timer = undefined;
        void refreshIncompleteJobs();
      }, 250);
    };
    const unsubscribe = subscribeLiveEvents(endpoint, event => {
      if (event.type === 'job_progress' || event.type === 'document_progress' || event.type === 'resync_required') refreshSoon();
    }, connected => { if (connected) refreshSoon(); });
    return () => {
      unsubscribe();
      clearTimeout(timer);
    };
  }, [endpoint, reconnecting, refreshIncompleteJobs]);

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
    const unsubVisibility = bridge.onOverlayVisibilityChange?.(setOverlayVisible);
    const unsubOverlayPrefs = bridge.onOverlayPreferencesChange?.(p => setOverlayPrefs(p));
    void bridge.getShortcutStatus?.().then(st => { if (st) setShortcutStatus(st); }).catch(() => undefined);
    const unsubShortcutStatus = bridge.onShortcutStatus?.(st => setShortcutStatus(st));
    const unsubNetwork = bridge.onNetworkState?.(st => setNetworkState(st.state));
    return () => {
      bootstrapRequest.current++;
      unsubCore?.();
      unsubShortcut();
      unsubVisibility?.();
      unsubOverlayPrefs?.();
      unsubShortcutStatus?.();
      unsubNetwork?.();
    };
  }, [bridge, loadBootstrap]);

  useEffect(() => {
    if (tab !== 'settings' || !endpoint || reconnecting) return;
    let active = true;
    const timer = setInterval(() => {
      void fetchSystemStatus(endpoint).then(sys => {
        if (active) {
          setStatus(previous => (previous
            ? { ...previous, worker: sys.worker, routes_health: sys.routes_health, local_llm: sys.local_llm, spend_guard: sys.spend_guard }
            : sys));
        }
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

  async function handleJobControl(jobId: string, action: 'pause' | 'resume' | 'cancel') {
    if (!endpoint) return;
    if (jobActionBusyId) return;
    setJobError(null);
    setJobActionBusyId(jobId);
    try {
      await controlJob(endpoint, jobId, action);
    } catch (err) {
      setJobError(err instanceof Error ? err.message : '更新任务失败');
    } finally {
      await refreshIncompleteJobs();
      setJobActionBusyId(null);
    }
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
        const models = report.modelsPreserved ? ` 已保留本机 ${report.modelFiles ?? 0} 个离线模型文件。` : '';
        const restart = report.restartError ? ` ${report.restartError}` : '';
        setBackupNotice({ error: !!report.restartError, text: text + previous + missing + models + restart });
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
      <LiveCaptureProvider
        endpoint={endpoint}
        bridge={bridge}
        onCaptureLockChange={setRecordingActive}
        onGlobalWarningChange={setRecordingWarning}
      >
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
          jobsDrawerOpen={jobsDrawerOpen}
          setJobsDrawerOpen={setJobsDrawerOpen}
          endpoint={endpoint}
          reconnecting={reconnecting}
          workspaceVersion={workspaceVersion}
          courseListVersion={courseListVersion}
          setCourseListVersion={setCourseListVersion}
          status={status}
          incompleteJobs={incompleteJobs}
          jobActionBusyId={jobActionBusyId}
          onJobControl={handleJobControl}
          jobError={jobError}
          onRefreshJobs={() => { setJobError(null); return refreshIncompleteJobs(); }}
          onShortcutStatusChange={setShortcutStatus}
          loading={loading}
          error={error}
          overlayVisible={overlayVisible}
          overlayPrefs={overlayPrefs}
          shortcutEvent={shortcutEvent}
          shortcutStatus={shortcutStatus}
          networkState={networkState}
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
      </LiveCaptureProvider>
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
  jobsDrawerOpen: boolean;
  setJobsDrawerOpen: (v: boolean) => void;
  endpoint: CoreEndpoint | null;
  reconnecting: boolean;
  workspaceVersion: number;
  courseListVersion: number;
  setCourseListVersion: (v: number | ((p: number) => number)) => void;
  status: SystemStatus | null;
  incompleteJobs: JobRecord[];
  jobActionBusyId: string | null;
  onJobControl: (jobId: string, action: 'pause' | 'resume' | 'cancel') => Promise<void>;
  onRefreshJobs: () => Promise<void>;
  jobError: string | null;
  onShortcutStatusChange: (status: ShortcutStatus) => void;
  loading: boolean;
  error: string | null;
  overlayVisible: boolean;
  overlayPrefs: OverlayPreferences;
  shortcutEvent: { action: string; seq: number } | null;
  shortcutStatus: ShortcutStatus | null;
  networkState: 'online' | 'offline' | 'proxy_updated';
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
  const isSplitMode = SPLIT_PANE_TABS.has(tab) && Boolean(endpoint);

  function jumpToJobTab(jobType: string) {
    props.setJobsDrawerOpen(false);
    if (jobType.includes('document') || jobType.includes('repair') || jobType.includes('summary')) {
      setTab('review');
    } else if (jobType.includes('mock') || jobType.includes('exam')) {
      setTab('exam');
    } else if (jobType.includes('rag')) {
      setTab('tutor');
    } else {
      setTab('courses');
    }
  }

  const globalBanners = (
    <>
      {props.error ? <p role="alert" className="banner error">{props.error}</p> : null}
      {props.reconnecting && !props.backupBusy ? (
        <p role="status" className="banner warn">
          正在重新连接 Go Core。{props.recordingActive ? '录音仍会保存到本地。' : '请稍等片刻。'}
        </p>
      ) : null}
      {props.networkState === 'offline' ? (
        <div role="status" className="banner warn flex items-center gap-2">
          <WifiOff className="w-4 h-4 shrink-0" />
          <span>当前处于离线状态：本地录音、PPT/PDF 阅读、FTS5 检索与离线语音引擎均可正常使用。</span>
        </div>
      ) : null}
      {props.shortcutStatus?.conflicts && props.shortcutStatus.conflicts.length > 0 ? (
        <div role="status" className="banner warn flex flex-wrap items-center justify-between gap-2">
          <span className="flex items-center gap-1.5">
            <AlertTriangle className="w-4 h-4 shrink-0" />
            部分全局快捷键被系统或其他软件占用：{props.shortcutStatus.conflicts.join('、')}
          </span>
          <Button size="xs" variant="secondary" onClick={() => setTab('settings')}>去自定义热键</Button>
        </div>
      ) : null}
      {status?.spend_guard?.paused ? (
        <div role="status" className="banner warn flex flex-wrap items-center justify-between gap-2">
          <span>
            月度后台预算上限已触发（已用 ¥{status.spend_guard.used_cny.toFixed(2)} / ¥{status.spend_guard.monthly_hard_cny.toFixed(2)}），后台批任务已暂停；课上实时字幕、翻译与救场不受影响。
          </span>
          <Button size="xs" variant="secondary" onClick={() => setTab('usage')}>查看用量与预算</Button>
        </div>
      ) : null}
      {props.jobError && !props.jobsDrawerOpen && <p role="alert" className="banner error">{props.jobError}</p>}
      {props.incompleteJobs.length > 0 || props.jobError ? (
        <div role="status" className="banner warn flex flex-wrap items-center justify-between gap-2">
          <span>
            {props.jobError ? '后台任务需要检查。' : `检测到 ${props.incompleteJobs.length} 个未完成的后台断点任务（可继续恢复，不会丢失已完成进度）。`}
          </span>
          <Button size="xs" variant="secondary" onClick={() => props.setJobsDrawerOpen(true)}>
            查看并管理任务
          </Button>
        </div>
      ) : null}
      {status?.recovered_lectures ? (
        <p role="status" className="banner info">
          已恢复 {status.recovered_lectures} 节录制中断的课时。已落盘的录音分片可继续转写。
        </p>
      ) : null}
      {!props.onboardingDismissed && status && !status.providers.deepseek && !status.providers.siliconflow && !status.providers.vision && !status.providers.custom_llm && tab !== 'settings' ? (
        <section className="rounded-2xl p-3.5 bg-[var(--ll-surface)] border border-[var(--ll-border)] shadow-[var(--ll-shadow-sm)] flex flex-wrap items-center justify-between gap-3" aria-label="首启快速配置引导">
          <div>
            <strong className="text-[13.5px]">欢迎使用 LectureLens · 30 秒完成首启配置</strong>
            <p className="mt-0.5 mb-0 text-[12px] text-[var(--ll-muted)]">仅需填入 1 个 DeepSeek / 硅基流动 / 百炼 Key（系统钥匙串加密托管），即可开启实时双语意译、并发 OCR 与考点预测；不填也可纯离线使用。</p>
          </div>
          <div className="flex items-center gap-2">
            <Button size="xs" variant="primary" onClick={() => props.setOnboardingOpen(true)}>打开 3 步向导</Button>
            <Button size="xs" variant="secondary" onClick={() => setTab('settings')}>去配置 API →</Button>
            <Button size="xs" variant="ghost" onClick={() => props.setOnboardingDismissed(true)}>稍后再说</Button>
          </div>
        </section>
      ) : null}
      {(props.recordingActive || props.recordingWarning) && tab !== 'courses' ? (
        <div role="status" className={`${props.recordingWarning ? 'banner warn' : 'banner info'} flex flex-wrap items-center justify-between gap-2`}>
          {props.recordingWarning ?? '当前课时录音尚未结束。'}{' '}
          <button type="button" className="btn secondary small" onClick={() => setTab('courses')}>返回录音控制</button>
        </div>
      ) : null}
    </>
  );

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

        <main
          className={
            isSplitMode
              ? 'flex-1 min-h-0 overflow-hidden flex flex-col ll-main-container'
              : 'flex-1 min-h-0 overflow-y-auto ll-scrollbar ll-main-container'
          }
        >
          <div
            className={
              isSplitMode
                ? 'flex-1 min-h-0 flex flex-col px-4 py-3 gap-2.5 overflow-hidden'
                : 'max-w-[1360px] mx-auto px-5 py-5 space-y-4'
            }
          >
            {globalBanners}

            {endpoint ? (
              <div className={tab === 'courses' ? 'flex-1 min-h-0 flex flex-col overflow-hidden' : 'hidden'} hidden={tab !== 'courses'}>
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
              <div className="flex-1 min-h-0 flex flex-col overflow-hidden">
                <ErrorBoundary label="课后三栏精修"><ReviewView endpoint={endpoint} /></ErrorBoundary>
              </div>
            ) : null}
            {tab === 'exam' && endpoint ? (
              <ErrorBoundary label="考点预测与自进化刷题"><ExamView endpoint={endpoint} /></ErrorBoundary>
            ) : null}
            {tab === 'tutor' && endpoint ? (
              <div className="flex-1 min-h-0 flex flex-col overflow-hidden">
                <ErrorBoundary label="AI 导师与知识图谱"><TutorGraphView endpoint={endpoint} /></ErrorBoundary>
              </div>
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
              <ErrorBoundary label="API 用量与余额看板">
                <UsageView endpoint={endpoint} bridge={props.bridge} status={status} onRefreshStatus={props.onRefresh} />
              </ErrorBoundary>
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
                  shortcutStatus={props.shortcutStatus}
                  onShortcutStatusChange={props.onShortcutStatusChange}
                  onRefresh={props.onRefresh}
                  onDataBackup={props.onDataBackup}
                  onOpenOnboarding={() => props.setOnboardingOpen(true)}
                />
              </ErrorBoundary>
            ) : null}
          </div>
        </main>
      </div>

      <Sheet
        open={props.jobsDrawerOpen}
        onOpenChange={props.setJobsDrawerOpen}
        title={`后台断点任务管理（${props.incompleteJobs.length}）`}
        description="支持暂停、续跑或取消未完成的后台长耗时任务，已完成进度会自动保留。"
      >
        <div className="space-y-3">
          <div className="flex justify-end">
            <Button size="xs" variant="secondary" onClick={() => void props.onRefreshJobs()}>
              <RefreshCw className="w-3.5 h-3.5" /> 刷新任务列表
            </Button>
          </div>
          {props.jobError && <p role="alert" className="banner error">{props.jobError}</p>}
          {props.incompleteJobs.length === 0 ? (
            <p className="hint text-center py-6">当前没有未完成的后台任务。</p>
          ) : (
            props.incompleteJobs.map(job => {
              const pct = job.progress_total > 0 ? Math.min(100, Math.round((job.progress_current / job.progress_total) * 100)) : 0;
              const busy = Boolean(props.jobActionBusyId);
              return (
                <div key={job.id} className="p-3.5 rounded-xl bg-[var(--ll-surface-subtle)] border border-[var(--ll-border)] space-y-2">
                  <div className="flex items-center justify-between gap-2">
                    <strong className="text-[13px]">{labelOf(JOB_TYPE_LABELS, job.job_type)}</strong>
                    <Badge tone={job.state === 'failed' ? 'danger' : job.state === 'running' ? 'accent' : 'warn'}>
                      {labelOf(JOB_STATE_LABELS, job.state)}
                    </Badge>
                  </div>
                  {job.progress_total > 0 ? (
                    <div className="space-y-1">
                      <div className="h-1.5 rounded-full bg-[var(--ll-border-strong)] overflow-hidden">
                        <div className="h-full bg-[var(--ll-accent)] rounded-full transition-all" style={{ width: `${pct}%` }} />
                      </div>
                      <p className="m-0 text-[11.5px] ll-mono text-[var(--ll-muted)]">
                        进度 {job.progress_current} / {job.progress_total} ({pct}%)
                      </p>
                    </div>
                  ) : null}
                  {job.pause_reason || job.error_code ? (
                    <p className="m-0 text-[12px] text-[var(--ll-warn)]">
                      {labelOf(REASON_LABELS, job.pause_reason || job.error_code)}
                    </p>
                  ) : null}
                  <div className="flex flex-wrap items-center gap-1.5 pt-1">
                    {job.state === 'paused' || job.state === 'failed' ? (
                      <Button size="xs" variant="primary" disabled={busy} onClick={() => void props.onJobControl(job.id, 'resume')}>
                        <Play className="w-3 h-3" /> 继续执行
                      </Button>
                    ) : null}
                    {job.state === 'running' || job.state === 'queued' ? (
                      <Button size="xs" variant="secondary" disabled={busy} onClick={() => void props.onJobControl(job.id, 'pause')}>
                        <Pause className="w-3 h-3" /> 暂停
                      </Button>
                    ) : null}
                    <Button size="xs" variant="danger" disabled={busy} onClick={() => void props.onJobControl(job.id, 'cancel')}>
                      <Square className="w-3 h-3" /> 取消
                    </Button>
                    <Button size="xs" variant="ghost" onClick={() => jumpToJobTab(job.job_type)}>
                      前往对应页面 →
                    </Button>
                  </div>
                </div>
              );
            })
          )}
        </div>
      </Sheet>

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
