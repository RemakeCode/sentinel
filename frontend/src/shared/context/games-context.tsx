import type { FC, ReactNode } from 'react';
import { showToast } from '@/shared/components/toast';
import { createContext, useCallback, useContext, useEffect, useRef, useState } from 'react';
import { LibrarySort, LibrarySyncStatus, type GameBasics, type LatestUnlock } from '@wa/sentinel/backend/steam';
import { Events } from '@wailsio/runtime';
import { GetLibrarySyncStatus, LoadAllCachedGameData, RefetchGameData } from '@wa/sentinel/backend/steam/service';
import LibrarySyncAlert from '@/shared/components/library-sync-alert';

interface GamesContextType {
  games: (GameBasics | null)[];
  latestUnlock: LatestUnlock | null;
  sort: LibrarySort;
  setSort: (sort: LibrarySort) => void;
  loading: boolean;
  syncStatus: LibrarySyncStatus;
  refresh: () => Promise<void>;
  refreshGame: (appID: string) => Promise<void>;
  isRefreshingGame: (appID: string) => boolean;
}

const GamesContext = createContext<GamesContextType | undefined>(undefined);

export const useGames = () => {
  const context = useContext(GamesContext);
  if (!context) {
    throw new Error('useGames must be used within a GamesProvider');
  }
  return context;
};

interface GamesProviderProps {
  children: ReactNode;
}

const SYNC_POLL_INTERVAL_MS = 1000;
const STORAGE_KEY = 'dashboard-sort';

const emptySyncStatus = new LibrarySyncStatus({ State: 'idle', Current: 0, Total: 0, Failed: 0 });

export const GamesProvider: FC<GamesProviderProps> = ({ children }) => {
  const [games, setGames] = useState<(GameBasics | null)[]>([]);
  const [latestUnlock, setLatestUnlock] = useState<LatestUnlock | null>(null);
  const [sort, setSortState] = useState<LibrarySort>(() => {
    const saved = localStorage.getItem(STORAGE_KEY) ?? localStorage.getItem('library-sort');
    return Object.values(LibrarySort).find((value) => value && value === saved)
      ?? LibrarySort.LibrarySortLatestUnlock;
  });
  const sortRef = useRef(sort);
  const requestRef = useRef(0);
  const setSort = (value: LibrarySort) => {
    if (value === sortRef.current) {
      return;
    }
    sortRef.current = value;
    setSortState(value);
    localStorage.setItem(STORAGE_KEY, value);
    void loadCachedGames(false);
  };
  const [loading, setLoading] = useState(true);
  const [syncStatus, setSyncStatus] = useState<LibrarySyncStatus>(emptySyncStatus);
  const [isInitialized, setIsInitialized] = useState(false);
  const [refreshingGameIDs, setRefreshingGameIDs] = useState<string[]>([]);
  const refreshingGameIDsRef = useRef<Set<string>>(new Set());
  const lastSyncCurrentRef = useRef(0);

  const setRefreshingState = (updater: (current: Set<string>) => Set<string>) => {
    const next = updater(new Set(refreshingGameIDsRef.current));
    refreshingGameIDsRef.current = next;
    setRefreshingGameIDs(Array.from(next));
  };

  const replaceGame = (updatedGame: GameBasics) => {
    setGames((current) =>
      current.map((game) => {
        if (!game || game.AppID !== updatedGame.AppID) {
          return game;
        }

        return updatedGame;
      })
    );
  };

  const loadCachedGames = useCallback(async (showLoading = false) => {
    const request = ++requestRef.current;
    if (showLoading) {
      setLoading(true);
    }

    try {
      const data = await LoadAllCachedGameData(sortRef.current);
      if (request === requestRef.current && data) {
        setGames(data.games);
        setLatestUnlock(data.latestUnlock);
      }
      return data?.games ?? [];
    } catch (error) {
      console.error(error);
      return [];
    } finally {
      if (showLoading) {
        setLoading(false);
      }
    }
  }, []);

  const refresh = useCallback(async () => {
    await loadCachedGames(true);
  }, [loadCachedGames]);

  const refreshGame = async (appID: string) => {
    if (!appID || refreshingGameIDsRef.current.has(appID)) {
      return;
    }

    setRefreshingState((current) => {
      current.add(appID);
      return current;
    });

    try {
      const refreshedGame = await RefetchGameData(appID);

      if (!refreshedGame) {
        throw new Error(`No refreshed game data returned for appID ${appID}`);
      }

      replaceGame(refreshedGame);
      await loadCachedGames(false);
      showToast(`${refreshedGame.Name || 'Game'} refreshed`);
    } catch (error) {
      console.error(`Failed to refresh game ${appID}:`, error);
      showToast('Failed to refresh game', 'danger');
      throw error;
    } finally {
      setRefreshingState((current) => {
        current.delete(appID);
        return current;
      });
    }
  };

  const isRefreshingGame = (appID: string) => refreshingGameIDs.includes(appID);

  const refreshGameRef = useRef(refreshGame);

  useEffect(() => {
    refreshGameRef.current = refreshGame;
  });

  useEffect(() => {
    const unsubscribers: (() => void)[] = [];

    const handleDataUpdated = async () => {
      if (isInitialized) {
        await refresh();
      }
    };

    unsubscribers.push(Events.On('sentinel::data-updated', handleDataUpdated));

    return () => {
      unsubscribers.forEach((unsub) => unsub());
    };
  }, [isInitialized, refresh]);

  useEffect(() => {
    const handleInitialLoad = async () => {
      try {
        const [data, currentSyncStatus] = await Promise.all([
          loadCachedGames(false),
          GetLibrarySyncStatus()
        ]);

        setSyncStatus(currentSyncStatus);
        lastSyncCurrentRef.current = currentSyncStatus.Current;
        setIsInitialized(currentSyncStatus.State !== 'running');

        if (data.length > 0 || currentSyncStatus.State !== 'running') {
          setLoading(false);
        }
      } catch (e) {
        console.error(e);
        setIsInitialized(true);
        setLoading(false);
      }
    };
    handleInitialLoad();
  }, [loadCachedGames]);

  useEffect(() => {
    if (syncStatus.State !== 'running' && syncStatus.State !== 'idle') {
      return;
    }

    let active = true;
    let intervalID: number;

    const pollSyncStatus = async () => {
      try {
        const currentSyncStatus = await GetLibrarySyncStatus();

        if (!active) {
          return;
        }

        const previousCurrent = lastSyncCurrentRef.current;
        setSyncStatus(currentSyncStatus);

        if (currentSyncStatus.State === 'running' && currentSyncStatus.Current > previousCurrent) {
          lastSyncCurrentRef.current = currentSyncStatus.Current;
          const data = await loadCachedGames(false);
          if (data.length > 0) {
            setLoading(false);
          }
        }

        if (currentSyncStatus.State === 'done' || currentSyncStatus.State === 'error') {
          await loadCachedGames(false);
          setLoading(false);
          setIsInitialized(true);
          active = false;
          window.clearInterval(intervalID);
        }
      } catch (error) {
        console.error(error);
      }
    };

    void pollSyncStatus();
    intervalID = window.setInterval(pollSyncStatus, SYNC_POLL_INTERVAL_MS);

    return () => {
      active = false;
      window.clearInterval(intervalID);
    };
  }, [loadCachedGames]);

  useEffect(() => {
    const unsubscribe = Events.On('sentinel::refresh-game-requested', (event: { data: string }) => {
      void refreshGameRef.current(event.data);
    });

    return () => unsubscribe();
  }, []);

  return (
    <GamesContext.Provider value={{ games, latestUnlock, sort, setSort, loading, syncStatus, refresh, refreshGame, isRefreshingGame }}>
      <LibrarySyncAlert syncStatus={syncStatus} />
      {children}
    </GamesContext.Provider>
  );
};
