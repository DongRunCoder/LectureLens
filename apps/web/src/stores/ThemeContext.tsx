import { createContext, useCallback, useContext, useEffect, useState, type ReactNode } from 'react';
import type { DesktopBridge } from '../shared/desktop';

export type ThemeMode = 'system' | 'light' | 'dark';

interface ThemeContextValue {
  mode: ThemeMode;
  resolved: 'light' | 'dark';
  setMode: (mode: ThemeMode) => void;
  cycleMode: () => void;
}

const STORAGE_KEY = 'lecturelens:theme-mode';

function readStoredMode(): ThemeMode {
  try {
    const raw = window.localStorage.getItem(STORAGE_KEY);
    if (raw === 'light' || raw === 'dark' || raw === 'system') return raw;
  } catch {
    // Ignore storage failures in restricted environments.
  }
  return 'system';
}

function detectBrowserDark(): boolean {
  try {
    return typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(prefers-color-scheme: dark)').matches
      : false;
  } catch {
    return false;
  }
}

const ThemeContext = createContext<ThemeContextValue>({
  mode: 'system',
  resolved: 'light',
  setMode: () => undefined,
  cycleMode: () => undefined,
});

export function ThemeProvider({ bridge, children }: { bridge?: DesktopBridge; children: ReactNode }) {
  const [mode, setModeState] = useState<ThemeMode>(readStoredMode);
  const [systemTheme, setSystemTheme] = useState<'light' | 'dark'>(() => (detectBrowserDark() ? 'dark' : 'light'));

  useEffect(() => {
    let active = true;
    void bridge?.getPlatformInfo?.().then(info => {
      if (active && (info.systemTheme === 'dark' || info.systemTheme === 'light')) {
        setSystemTheme(info.systemTheme);
      }
    }).catch(() => undefined);

    const unsubDesktop = bridge?.onSystemThemeChange?.(ev => {
      if (active) setSystemTheme(ev.systemTheme);
    });

    const media = typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(prefers-color-scheme: dark)')
      : null;
    const onMedia = (ev: MediaQueryListEvent) => {
      if (active) setSystemTheme(ev.matches ? 'dark' : 'light');
    };
    media?.addEventListener?.('change', onMedia);

    return () => {
      active = false;
      unsubDesktop?.();
      media?.removeEventListener?.('change', onMedia);
    };
  }, [bridge]);

  const resolved: 'light' | 'dark' = mode === 'system' ? systemTheme : mode;

  useEffect(() => {
    const root = document.documentElement;
    if (resolved === 'dark') {
      root.classList.add('dark');
    } else {
      root.classList.remove('dark');
    }
  }, [resolved]);

  const setMode = useCallback((next: ThemeMode) => {
    setModeState(next);
    try {
      window.localStorage.setItem(STORAGE_KEY, next);
    } catch {
      // Ignore storage error.
    }
  }, []);

  const cycleMode = useCallback(() => {
    setMode(mode === 'system' ? 'light' : mode === 'light' ? 'dark' : 'system');
  }, [mode, setMode]);

  return (
    <ThemeContext.Provider value={{ mode, resolved, setMode, cycleMode }}>
      {children}
    </ThemeContext.Provider>
  );
}

export function useTheme(): ThemeContextValue {
  return useContext(ThemeContext);
}
