import { execFile, spawn } from 'node:child_process';
import { createInterface } from 'node:readline';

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

interface WorkspaceLease {
  held(): boolean;
  stop(): Promise<void>;
}

// A separate Core process protects recording writes even when the HTTP service
// crashes and Electron is waiting to reconnect. Closing stdin releases the lease.
export async function holdWorkspace(binaryPath: string, dataDir: string): Promise<WorkspaceLease> {
  const child = spawn(binaryPath, ['--data-dir', dataDir, '--workspace-lease'], { windowsHide: true });
  const ended = new Promise<void>(resolve => child.once('close', () => resolve()));
  const lines = createInterface({ input: child.stdout });
  let output = '';
  child.stderr.setEncoding('utf8');
  child.stderr.on('data', (chunk: string) => { output = (output + chunk).slice(-8192); });
  child.stdin.on('error', () => { /* The child can exit before stdin is closed. */ });
  const lease: WorkspaceLease = {
    held: () => child.exitCode === null && child.signalCode === null,
    async stop() {
      child.stdin.end();
      const timer = setTimeout(() => child.kill(), 3000);
      try { await ended; } finally { clearTimeout(timer); }
    },
  };
  try {
    await new Promise<void>((resolve, reject) => {
      child.once('error', reject);
      void ended.then(() => reject(new Error(output.trim() || '无法锁定本地工作区。')));
      lines.once('line', (line: string) => {
        try {
          const report = JSON.parse(line);
          if (!Number.isInteger(report.schemaVersion) || report.schemaVersion <= 0 ||
              report.schemaVersion !== report.maxSchemaVersion || report.pendingUpgrade !== false) {
            throw new Error('本地工作区未准备就绪。');
          }
          if (report.backupPath) console.info('LectureLens 升级前备份', report.backupPath);
          resolve();
        } catch (err) { reject(err); }
      });
    });
    return lease;
  } catch (err) {
    await lease.stop();
    throw err;
  } finally {
    lines.close();
  }
}

export function runDataBackup(
  binaryPath: string, dataDir: string, operation: 'backup' | 'restore', archive: string,
): Promise<DataBackupReport> {
  const flag = operation === 'backup' ? '--backup-to' : '--restore-from';
  return new Promise((resolve, reject) => {
    execFile(binaryPath, ['--data-dir', dataDir, flag, archive], { windowsHide: true }, (err, stdout, stderr) => {
      if (err) {
        reject(new Error(stderr.trim() || '无法运行本地备份服务。'));
        return;
      }
      try {
        resolve(JSON.parse(stdout) as DataBackupReport);
      } catch (parseError) {
        reject(parseError);
      }
    });
  });
}
