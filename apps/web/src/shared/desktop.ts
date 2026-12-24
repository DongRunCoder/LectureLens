export interface CoreEndpoint {
  baseUrl: string;
  token: string;
}

export interface SecretPayload {
  deepseek?: string;
  siliconflow?: string;
  vision?: string;
  cloud_asr?: string;
  bailian_asr?: string;
  bailian_asr_reuse_disabled?: boolean;
  siliconflow_reuse_disabled?: boolean;
  bailian_asr_workspace?: string;
  bailian_asr_region?: string;
  embedding?: string;
  embedding_base_url?: string;
  embedding_model?: string;
  canvas_token?: string;
  canvas_base_url?: string;
  // Phase 1-3 advanced routing, custom OpenAI-compatible gateway, local Ollama & proxy
  deepseek_chat_model?: string;
  deepseek_reasoner_model?: string;
  deepseek_ocr_model?: string;
  siliconflow_chat_model?: string;
  siliconflow_ocr_model?: string;
  dashscope_chat_model?: string;
  dashscope_ocr_model?: string;
  custom_llm_base_url?: string;
  custom_llm_api_key?: string;
  custom_llm_model?: string;
  local_llm_enabled?: boolean;
  local_llm_base_url?: string;
  local_llm_model?: string;
  local_llm_num_ctx?: number;
  rerank_enabled?: boolean;
  proxy_mode?: 'follow_system' | 'direct' | 'custom' | '';
  proxy_url?: string;
}

export interface OverlayPreferences {
  opacity: number;
  fontSize: 'sm' | 'md' | 'lg';
  clickThrough: boolean;
}

export interface PlatformInfo {
  platform: string;
  isMaximized: boolean;
  systemTheme: 'light' | 'dark';
}

export interface AudioSourceItem {
  displayId?: string;
  id: string;
  name: string;
  kind: 'screen' | 'window';
}

export interface PowerState {
  state: 'suspend' | 'resume';
  recordingActive: boolean;
  sessionConfirmed: boolean;
  requiresDeviceCheck: boolean;
}

export interface ShortcutStatus {
  bindings?: Record<string, string>;
  active: boolean;
  registered: string[];
  conflicts: string[];
}

export interface RecordingIssues {
  lectureChunks: number;
  unassignedChunks: number;
  drafts?: { seqIndex: number; reason: string; quarantinable: boolean }[];
}

export interface RecordingChunkPayload {
  lectureId: string;
  seqIndex: number;
  startMs: number;
  endMs: number;
  captureId?: string;
  audioLocalOnly?: boolean;
  translate: boolean;
  audio: ArrayBuffer;
}

export interface DataBackupReport {
  path: string;
  previousPath?: string;
  missingFiles?: number;
  schemaVersion?: number;
  estimatedBytes?: number;
  modelsPreserved?: boolean;
  modelFiles?: number;
  modelBytes?: number;
  restartError?: string;
}

export interface DesktopBridge {
  onNetworkState?(handler: (status: { state: 'online' | 'offline' | 'proxy_updated' }) => void): () => void;
  resolveSystemProxy?(targetUrl: string): Promise<{ proxyUrl: string }>;
  getCoreEndpoint(): Promise<CoreEndpoint>;
  onCoreConnection?(handler: (endpoint: CoreEndpoint | null) => void): () => void;
  toggleOverlay(): Promise<{ visible: boolean }>;
  listProfiles?(): Promise<string[]>;
  saveProfile?(name: string): Promise<void>;
  activateProfile?(name: string): Promise<{ saved: boolean; encryptedWithOS: boolean; synced: boolean }>;
  exportProfile?(password: string): Promise<boolean>;
  importProfile?(password: string): Promise<{ saved: boolean; encryptedWithOS: boolean; synced: boolean } | null>;
  loadLocalEnv?(): Promise<{ saved: boolean; encryptedWithOS: boolean; synced: boolean }>;
  getSecretStoreStatus?(): Promise<{
    env?: 'disabled' | 'idle' | 'seeded' | 'session' | 'failed';
    state: 'empty' | 'memory' | 'ready' | 'locked' | 'corrupt' | 'unavailable'; encryptedWithOS: boolean;
  }>;
  recoverSecretStore?(confirmed: boolean): Promise<{ saved: boolean; synced: boolean; backup: string }>;
  saveSecrets(payload: SecretPayload): Promise<{ saved: boolean; encryptedWithOS: boolean; synced?: boolean }>;
  createDataBackup?(): Promise<DataBackupReport | null>;
  restoreDataBackup?(): Promise<DataBackupReport | null>;
  restorePreviousWorkspace?(): Promise<DataBackupReport | null>;
  openExternal?(url: string): Promise<{ opened: boolean }>;
  listAudioSources?(): Promise<AudioSourceItem[]>;
  selectAudioSource?(sourceId: string | null): Promise<{ selected: string | null }>;
  captureScreenPng?(displayId?: string | number): Promise<{
    ok: boolean; pngBase64: string; ocrPngBase64?: string; displayId?: string; width?: number; height?: number;
    compressed?: boolean; warning?: string;
  }>;
  setOverlayContentHeight?(height: number): Promise<void>;
  saveRecordingChunk?(chunk: RecordingChunkPayload): Promise<void>;
  saveRecordingCheckpoint?(chunk: RecordingChunkPayload): Promise<void>;
  getPendingRecordingPosition?(lectureId: string): Promise<{ nextSeqIndex: number; endMs: number; count: number }>;
  quarantineRecordingDrafts?(lectureId: string): Promise<{ moved: number; issues: RecordingIssues }>;
  getRecordingSpoolIssues?(lectureId: string): Promise<RecordingIssues>;
  setRecordingActive?(active: boolean, lectureId?: string, phase?: 'starting' | 'capturing' | 'paused' | 'saving', selection?: { captureId?: string; audioLocalOnly?: boolean }): Promise<void>;
  setShortcutBindings?(bindings: Record<string, string>): Promise<ShortcutStatus>;
  notifyRecordingInterrupted?(): Promise<void>;
  onPowerState?(handler: (state: PowerState) => void): () => void;
  getShortcutStatus?(): Promise<ShortcutStatus>;
  onShortcutStatus?(handler: (status: ShortcutStatus) => void): () => void;
  onRecordingClose?(handler: () => Promise<boolean>): () => void;
  onShortcutAction(handler: (action: string) => void): () => void;
  // Frameless window chrome & Overlay v2 preferences
  windowMinimize?(): Promise<void>;
  windowToggleMaximize?(): Promise<{ maximized: boolean }>;
  windowClose?(): Promise<void>;
  getPlatformInfo?(): Promise<PlatformInfo>;
  onWindowStateChange?(handler: (state: { isMaximized: boolean }) => void): () => void;
  onSystemThemeChange?(handler: (state: { systemTheme: 'light' | 'dark' }) => void): () => void;
  onOverlayVisibilityChange?(handler: (visible: boolean) => void): () => void;
  getOverlayPreferences?(): Promise<OverlayPreferences>;
  setOverlayPreferences?(prefs: Partial<OverlayPreferences>): Promise<OverlayPreferences>;
  setOverlayMousePassthrough?(ignore: boolean): Promise<void>;
  onOverlayPreferencesChange?(handler: (prefs: OverlayPreferences) => void): () => void;
}

declare global {
  interface Window {
    lectureLens?: DesktopBridge;
  }
}

export function getDesktopBridge(): DesktopBridge | undefined {
  return window.lectureLens;
}
