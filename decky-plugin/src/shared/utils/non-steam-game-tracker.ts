import { findModuleExport } from '@decky/ui';
import { EDisplayStatus, EAppType } from '@decky/ui/dist/globals/steam-client/App';
import { sentinelLogger } from '@/shared/utils/logger';

export interface NonSteamGame {
  appId: number;
  name: string;
  isRunning: boolean;
}

interface SteamAppOverview {
  appid: number;
  display_name: string;
  app_type: number;
  local_per_client_data?: { display_status: number };
}

interface SteamAppStore {
  m_bIsInitialized: boolean;
  m_mapApps: Map<number, SteamAppOverview>;
}

type Reaction = (
  expression: () => string,
  effect: (snapshot: string) => void,
  options: { fireImmediately: boolean }
) => TrackerCleanup;

export type TrackerStatus = 'initializing' | 'ready' | 'failed';
export type TrackerCleanup = () => void;

const MAX_INIT_ATTEMPTS = 20;
const INITIAL_RETRY_DELAY_MS = 250;
const MAX_RETRY_DELAY_MS = 2000;

let cache: Map<number, NonSteamGame> = new Map();

let changeListeners: Set<() => void> = new Set();
let statusListeners: Set<(status: TrackerStatus) => void> = new Set();
let trackerStatus: TrackerStatus = 'initializing';
let retryTimer: ReturnType<typeof setTimeout> | null = null;
let cleanupAppOverview: TrackerCleanup | null = null;
let initRun = 0;

function notifyListeners() {
  changeListeners.forEach((listener) => listener());
}

function notifyStatusListeners() {
  statusListeners.forEach((listener) => listener(trackerStatus));
}

function setTrackerStatus(status: TrackerStatus) {
  if (trackerStatus === status) return;
  trackerStatus = status;
  notifyStatusListeners();
}

export function subscribeToGameChanges(callback: () => void): () => void {
  changeListeners.add(callback);
  return () => {
    changeListeners.delete(callback);
  };
}

export function subscribeToTrackerStatus(callback: (status: TrackerStatus) => void): TrackerCleanup {
  statusListeners.add(callback);
  callback(trackerStatus);
  return () => {
    statusListeners.delete(callback);
  };
}

export function getTrackerStatus(): TrackerStatus {
  return trackerStatus;
}

function clearRetryTimer() {
  if (!retryTimer) return;
  clearTimeout(retryTimer);
  retryTimer = null;
}

export function initTracker(): TrackerCleanup {
  initRun++;
  const currentRun = initRun;
  let disposed = false;

  clearRetryTimer();
  cleanupAppOverview?.();
  cleanupAppOverview = null;
  setTrackerStatus('initializing');

  const cleanup = () => {
    if (disposed) return;
    disposed = true;
    if (currentRun !== initRun) return;
    clearRetryTimer();
    cleanupAppOverview?.();
    cleanupAppOverview = null;
  };

  const attemptInit = (attempt: number) => {
    if (disposed || currentRun !== initRun) return;

    const store = globalThis.appStore as unknown as SteamAppStore | undefined;
    const reaction = findModuleExport((value: unknown) => typeof value === 'function' && value.name === 'reaction') as
      | Reaction
      | undefined;

    if (!store?.m_bIsInitialized || !store.m_mapApps || !reaction) {
      if (attempt >= MAX_INIT_ATTEMPTS) {
        const missing = [
          !store?.m_bIsInitialized || !store.m_mapApps ? 'initialized Steam app store' : null,
          !reaction ? 'MobX reaction' : null
        ].filter(Boolean);

        sentinelLogger.error('Failed to initialize Sentinel game tracker. Missing:', missing.join(', '));
        setTrackerStatus('failed');
        return;
      }

      const delay = Math.min(INITIAL_RETRY_DELAY_MS * attempt, MAX_RETRY_DELAY_MS);
      retryTimer = setTimeout(() => attemptInit(attempt + 1), delay);
      return;
    }

    try {
      cleanupAppOverview = reaction(
        () =>
          JSON.stringify(
            Array.from(store.m_mapApps.values())
              .filter((app) => app?.app_type === EAppType.Shortcut)
              .map((app) => ({
                appId: app.appid,
                name: app.display_name,
                isRunning: app.local_per_client_data?.display_status === EDisplayStatus.Running
              }))
          ),
        (snapshot) => {
          const games = JSON.parse(snapshot) as NonSteamGame[];
          cache = new Map(games.map((game) => [game.appId, game]));
          notifyListeners();
        },
        { fireImmediately: true }
      );
      setTrackerStatus('ready');
    } catch (e) {
      sentinelLogger.error('Failed to register Sentinel game tracker:', e);
      setTrackerStatus('failed');
    }
  };

  attemptInit(1);
  return cleanup;
}

export function runningGames(): NonSteamGame[] {
  return Array.from(cache.values()).filter((game) => game.isRunning);
}

export function nonSteamGames(): NonSteamGame[] {
  return Array.from(cache.values());
}
