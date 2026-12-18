export interface CoreEndpoint {
  baseUrl: string;
  token: string;
}

export interface SecretPayload {
  deepseek?: string;
  siliconflow?: string;
  vision?: string;
  cloud_asr?: string;
  embedding?: string;
  embedding_base_url?: string;
  embedding_model?: string;
  canvas_token?: string;
  canvas_base_url?: string;
}

export interface AudioSourceItem {
  id: string;
  name: string;
  kind: 'screen' | 'window';
}

export interface DesktopBridge {
  getCoreEndpoint(): Promise<CoreEndpoint>;
  toggleOverlay(): Promise<{ visible: boolean }>;
  saveSecrets(payload: SecretPayload): Promise<{ saved: boolean; encryptedWithOS: boolean }>;
  openExternal?(url: string): Promise<{ opened: boolean }>;
  listAudioSources?(): Promise<AudioSourceItem[]>;
  selectAudioSource?(sourceId: string | null): Promise<{ selected: string | null }>;
  captureScreenPng?(): Promise<{ ok: boolean; pngBase64: string }>;
  onShortcutAction(handler: (action: string) => void): () => void;
}

declare global {
  interface Window {
    lectureLens?: DesktopBridge;
  }
}

export function getDesktopBridge(): DesktopBridge | undefined {
  return window.lectureLens;
}
