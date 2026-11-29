import { type Context, type FC, useCallback, useContext, useEffect, useLayoutEffect, useRef, useState } from 'react';
import {
  DialogHeader,
  Focusable,
  Menu,
  MenuItem,
  Navigation,
  ProgressBar,
  ReactRouter,
  ScrollPanel,
  showContextMenu
} from '@decky/ui';
import { toaster } from '@decky/api';
import { FaArrowDown, FaArrowUp, FaClock, FaPercent } from 'react-icons/fa6';
import missingCover from '../../../../frontend/src/assets/images/missing-cover.png';
import { LibraryImage, libraryImageClassName } from '@/shared/components/library-image';
import { EmptyState } from '@/shared/components/empty-state';
import LoadingSpinner from '@/shared/components/loading-spinner';
import { ASSET_URL, BASE_URL, Fetcher } from '@/shared/utils/fetcher';
import { computeProgress, unlockDate } from '@/shared/utils/utils';
import {
  LibrarySort,
  type achievement,
  type GameBasics,
  type LibraryData
} from '@/shared/types/_generated/sentinel/backend/steam/models';
import { decorateGames, type AppConfig, type DeckyGameBasics } from '@/shared/utils/steamgrid';
import { styles } from '@/shared/styles';
import { subscribeLibraryUpdates } from '@/shared/utils/library-update-events';

//language=css
const libraryStyles = `
  .sentinel-library-scroll {
    --sentinel-library-scroll-inset: 2.8vw;
    --sentinel-library-grid-inset: 8px;
    display: flex;
    flex-direction: column;
    height: calc(100vh - var(--basicui-header-height) - var(--gamepadui-current-footer-height) - 24px);
    min-height: 0;
  }

  .sentinel-library-scroll > div:not(.sentinel-library-toolbar) {
    flex: 1;
    min-height: 0;
    box-sizing: border-box;
    padding: 12px var(--sentinel-library-scroll-inset) 44px;
    scroll-padding-bottom: 44px;
  }

  .sentinel-library-grid {
    display: grid;
    grid-template-columns: repeat(auto-fill, 172px);
    grid-auto-rows: 258px;
    column-gap: 16px;
    row-gap: 42px;
    justify-content: space-between;
    padding-inline: var(--sentinel-library-grid-inset);
  }

  .sentinel-library-toolbar {
    flex-shrink: 0;
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-block-end: 8px;
    margin-inline: calc(var(--sentinel-library-scroll-inset) + var(--sentinel-library-grid-inset));
  }

  .sentinel-library-header {
    font-size: 24px;
    margin: 0;
  }

  .sentinel-library-sort {
    display: flex;
    align-items: center;
    gap: 6px;
  }

  .sentinel-library-sort-button {
    display: grid;
    place-items: center;
    width: 30px;
    height: 30px;
    border-radius: 4px;
    background: #272d38;
    color: #dcdedf;
    cursor: pointer;
  }

  .sentinel-library-sort-button[aria-pressed='true'],
  .sentinel-library-sort-button:hover,
  .sentinel-library-sort-button-focus {
    background: var(--virtualmenu-accent, var(--gpColor-Blue, #1a9fff));
    color: #1b1b1b;
  }

  .sentinel-library-loader {
    width: 100%;
    min-height: 60vh;
    display: flex;
    align-items: center;
    justify-content: center;
  }

  .sentinel-library-sync {
    width: max-content;
    height: 25px;
    border-radius: 4px;
    display: flex;
    align-items: center;
    justify-content: center;
    background: #1c1f24;
    position: fixed;
    transform: translate(-50%, -50%);
    left: 50%;
    padding-inline: 8px;
  }

  .sentinel-library-sync-meta {
    display: flex;
    align-items: center;
    gap: 12px;
    justify-content: space-between;
    font-size: 13px;
    font-weight: 700;
    letter-spacing: 0.03em;
    color: var(--gpColor-Blue, #1a9fff);
  }

  .sentinel-library-sync--error .sentinel-library-sync-meta {
    color: var(--gpColor-Red, #f04747);
  }

  .sentinel-library-image-featured {
    grid-column: span 2;
    position: relative;
    display: flex;
    min-width: 0;
    background: #1c1f24;
  }
  .sentinel-latest-unlock-content {
    display: flex;
    flex: 1;
    flex-direction: column;
    min-width: 0;
    overflow: hidden;
    border-radius: inherit;
  }

  .sentinel-latest-unlock-art {
    position: relative;
    flex: 1;
    min-height: 0;
    display: grid;
    place-items: center;
    background: #14171c;
  }
  .sentinel-latest-unlock-art img {
    width: 100%;
    height: 100%;
    object-fit: contain;
    position: absolute;
    inset: 0;
  }
  .sentinel-latest-unlock-pill {
    position: absolute;
    top: 10px;
    left: 10px;
    padding: 4px 9px;
    border-radius: 999px;
    background: #17191e;
    font-size: 12px;
    font-weight: 700;
  }
  .sentinel-latest-unlock-footer {
    padding: 10px 12px 12px;
  }
  .sentinel-latest-unlock-info {
    display: flex;
    align-items: center;
    justify-content: space-between;
    gap: 12px;
    margin-bottom: 8px;
  }
  .sentinel-latest-unlock-name {
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: var(--gpColor-Blue, #1a9fff);
    font-weight: 700;
  }
  .sentinel-latest-unlock-info time {
    display: block;
    overflow: hidden;
    text-overflow: ellipsis;
    white-space: nowrap;
    color: #b8bcbf;
    font-size: 12px;
  }
  .sentinel-latest-unlock-info strong {
    font-size: 26px;
  }
`;

const fetcher = new Fetcher();
const SYNC_POLL_INTERVAL_MS = 1000;
const SORT_STORAGE_KEY = 'sentinel-decky-library-sort';
const SORT_OPTIONS = [
  { value: LibrarySort.LibrarySortLatestUnlock, label: 'Latest unlock', icon: FaClock },
  { value: LibrarySort.LibrarySortNameAsc, label: 'A–Z', icon: FaArrowUp },
  { value: LibrarySort.LibrarySortNameDesc, label: 'Z–A', icon: FaArrowDown },
  { value: LibrarySort.LibrarySortCompletionDesc, label: 'Completion %', icon: FaPercent }
];

interface LibrarySnapshot {
  games: DeckyGameBasics[];
  featured: { game: DeckyGameBasics; achievement: achievement } | null;
}

function loadSavedSort() {
  try {
    const saved = globalThis.localStorage?.getItem(SORT_STORAGE_KEY);
    return SORT_OPTIONS.find(({ value }) => value === saved)?.value ?? LibrarySort.LibrarySortLatestUnlock;
  } catch {
    return LibrarySort.LibrarySortLatestUnlock;
  }
}

function resolveLibrary(config: AppConfig, { games, latestUnlock }: LibraryData): LibrarySnapshot {
  const decoratedGames = decorateGames(
    config,
    (games ?? []).filter((game) => game !== null)
  );
  if (!latestUnlock || latestUnlock.latestUnlock <= 0) {
    return { games: decoratedGames, featured: null };
  }

  const game = decoratedGames.find((game) => game.AppID === latestUnlock.appId);
  const achievement = game?.Achievement.List?.find(
    (item) => item?.CurrentAch?.earned && item.CurrentAch.earned_time === latestUnlock.latestUnlock
  );
  return { games: decoratedGames, featured: game && achievement ? { game, achievement } : null };
}

interface LibrarySyncStatus {
  State: string;
  Current: number;
  Total: number;
  Failed: number;
}

const emptySyncStatus: LibrarySyncStatus = { State: 'idle', Current: 0, Total: 0, Failed: 0 };

interface LibraryView {
  appId: string;
  scrollTop: number;
}

interface SteamRoute {
  history: {
    action: string;
    location: { pathname: string; state?: { sentinelLibraryView?: LibraryView; [key: string]: unknown } };
    replace(path: string, state: object): void;
  };
}

const SteamRouterContext = Object.values(ReactRouter).find(
  (value) => value !== null && typeof value === 'object' && 'displayName' in value && value.displayName === 'Router'
) as Context<SteamRoute>;

const unlockMonth = new Intl.DateTimeFormat('en-US', { month: 'short' });
const unlockTime = new Intl.DateTimeFormat(undefined, { hour: 'numeric', minute: '2-digit' });

const LatestUnlockCard = ({
  game,
  achievement,
  progress
}: NonNullable<LibrarySnapshot['featured']> & { progress: number }) => {
  const timestamp = unlockDate(achievement.CurrentAch.earned_time);
  const day = String(timestamp.getDate()).padStart(2, '0');
  const artwork = game.HeaderImage ? `${ASSET_URL}${game.HeaderImage}` : missingCover;

  return (
    <div className='sentinel-latest-unlock-content'>
      <div className='sentinel-latest-unlock-art'>
        <img
          src={artwork}
          alt=''
          className={libraryImageClassName}
          onError={(event) => {
            if (event.currentTarget.getAttribute('src') !== missingCover) {
              event.currentTarget.src = missingCover;
            }
          }}
          key={artwork}
        />
        <span className='sentinel-latest-unlock-pill'>Latest unlock</span>
      </div>
      <div className='sentinel-latest-unlock-footer'>
        <div className='sentinel-latest-unlock-info'>
          <div style={{ minWidth: 0 }}>
            <div className='sentinel-latest-unlock-name'>{achievement.DisplayName || achievement.Name}</div>
            <time dateTime={timestamp.toISOString()}>
              {`${day} ${unlockMonth.format(timestamp)}, ${timestamp.getFullYear()} · ${unlockTime.format(timestamp)}`}
            </time>
          </div>
          <strong>{progress}%</strong>
        </div>
        <ProgressBar nProgress={progress} focusable={false} />
      </div>
    </div>
  );
};

const LibraryPage: FC = () => {
  const { history } = useContext(SteamRouterContext);
  const [returnView] = useState(() =>
    history.action === 'POP' ? history.location.state?.sentinelLibraryView : undefined
  );
  const [restorePending, setRestorePending] = useState(Boolean(returnView));
  const gridRef = useRef<HTMLDivElement>(null);
  const [library, setLibrary] = useState<LibrarySnapshot>({ games: [], featured: null });
  const [sort, setSort] = useState(loadSavedSort);
  const sortRef = useRef(sort);
  const requestIdRef = useRef(0);
  const focusedElementRef = useRef<HTMLElement | null>(null);
  const [loading, setLoading] = useState(true);
  const [syncStatus, setSyncStatus] = useState<LibrarySyncStatus>(emptySyncStatus);
  const [isFailureDismissed, setIsFailureDismissed] = useState(false);
  const [refreshingGameIds, setRefreshingGameIds] = useState<string[]>([]);
  const refreshingGamesRef = useRef(new Set<string>());
  const lastSyncStatusRef = useRef<LibrarySyncStatus>(emptySyncStatus);

  useEffect(() => {
    if (syncStatus.State !== 'error') {
      setIsFailureDismissed(false);
      return undefined;
    }

    const timeoutId = setTimeout(() => setIsFailureDismissed(true), 10_000);
    return () => clearTimeout(timeoutId);
  }, [syncStatus.State]);

  const loadGames = useCallback(async () => {
    const requestId = ++requestIdRef.current;

    try {
      const [config, data] = await Promise.all([
        fetcher.get<AppConfig>(`${BASE_URL}/config`),
        fetcher.get<LibraryData>(`${BASE_URL}/games?sort=${sortRef.current}`)
      ]);
      if (requestId !== requestIdRef.current) return;

      const grid = gridRef.current;
      const active = grid?.ownerDocument.activeElement;
      focusedElementRef.current = active instanceof HTMLElement && grid?.contains(active) ? active : null;
      setLibrary(resolveLibrary(config, data));
    } catch {
      if (requestId === requestIdRef.current) {
        toaster.toast({ title: 'Error', body: 'Failed to load the Library' });
      }
    } finally {
      if (requestId === requestIdRef.current) {
        setLoading(false);
      }
    }
  }, []);

  useLayoutEffect(() => {
    const focused = focusedElementRef.current;
    focusedElementRef.current = null;
    if (focused?.isConnected && focused.ownerDocument.activeElement === focused.ownerDocument.body) {
      focused.focus();
    }
  }, [library]);

  useEffect(() => {
    let active = true;
    let intervalId: ReturnType<typeof setInterval> | undefined;

    const loadSyncStatus = async () => {
      try {
        return await fetcher.get<LibrarySyncStatus>(`${BASE_URL}/games/sync-status`);
      } catch {
        return null;
      }
    };

    const pollSyncStatus = async () => {
      const syncStatus = await loadSyncStatus();
      if (!active || !syncStatus) {
        return;
      }

      const previous = lastSyncStatusRef.current;
      const syncStarted = previous.State !== 'running' && syncStatus.State === 'running';
      const progressed =
        syncStatus.State === 'running' &&
        (syncStarted ? syncStatus.Current > 0 : syncStatus.Current > previous.Current);
      const reachedTerminalState =
        (syncStatus.State === 'done' || syncStatus.State === 'error') &&
        (previous.State !== syncStatus.State ||
          previous.Current !== syncStatus.Current ||
          previous.Total !== syncStatus.Total ||
          previous.Failed !== syncStatus.Failed);

      lastSyncStatusRef.current = syncStatus;
      setSyncStatus(syncStatus);

      if (progressed || reachedTerminalState) {
        await loadGames();
      }
    };

    void loadGames();
    void pollSyncStatus();
    intervalId = setInterval(pollSyncStatus, SYNC_POLL_INTERVAL_MS);

    return () => {
      active = false;
      requestIdRef.current++;
      if (intervalId) {
        clearInterval(intervalId);
      }
    };
  }, [loadGames]);

  useEffect(() => {
    return subscribeLibraryUpdates(() => {
      void loadGames();
    });
  }, [loadGames]);

  const handleRefreshGame = async (appId: string) => {
    if (!appId || refreshingGamesRef.current.has(appId)) {
      return;
    }

    refreshingGamesRef.current.add(appId);
    setRefreshingGameIds((current) => [...current, appId]);

    try {
      const refreshedGame = await fetcher.post<GameBasics>(`${BASE_URL}/games/${appId}/refresh`, {});
      await loadGames();
      toaster.toast({ title: 'Success', body: `${refreshedGame.Name || 'Game'} refreshed` });
    } catch {
      toaster.toast({ title: 'Error', body: 'Failed to refresh game' });
    } finally {
      refreshingGamesRef.current.delete(appId);
      setRefreshingGameIds((current) => current.filter((id) => id !== appId));
    }
  };

  const handleSortChange = (nextSort: LibrarySort) => {
    if (nextSort === sortRef.current) return;

    sortRef.current = nextSort;
    setSort(nextSort);
    try {
      globalThis.localStorage?.setItem(SORT_STORAGE_KEY, nextSort);
    } catch {
      // Storage can be unavailable in the Steam UI.
    }
    void loadGames();
  };

  const openGameContextMenu = (appId: string, parent?: EventTarget | null) => {
    showContextMenu(
      <Menu label='Game Actions'>
        <MenuItem
          disabled={refreshingGameIds.includes(appId)}
          onClick={() => {
            void handleRefreshGame(appId);
          }}
        >
          {refreshingGameIds.includes(appId) ? 'Refreshing...' : 'Refresh Game'}
        </MenuItem>
      </Menu>,
      parent ?? undefined
    );
  };

  const { games, featured } = library;
  const visibleGames = featured
    ? [featured.game, ...games.filter((game) => game.AppID !== featured.game.AppID)]
    : games;
  const isSyncRunning = syncStatus.State === 'running';
  const isSyncError = syncStatus.State === 'error';
  const syncMessage = isSyncError
    ? syncStatus.Failed > 0
      ? 'Metadata sync completed with failures'
      : 'Metadata sync failed'
    : 'Fetching metadata';
  const syncCount =
    isSyncError && syncStatus.Failed > 0
      ? `${syncStatus.Failed}/${syncStatus.Total} failed`
      : `${syncStatus.Current}/${syncStatus.Total}`;
  const showInitialSpinner = loading || (isSyncRunning && games.length < 1);
  const showEmptyState = !showInitialSpinner && games.length === 0;
  const returnGameId = games.some((game) => game.AppID === returnView?.appId) ? returnView?.appId : undefined;

  useEffect(() => {
    if (!restorePending || showInitialSpinner) return;
    const scroller = gridRef.current?.parentElement;
    if (!scroller) return;
    scroller.scrollTop = returnGameId ? (returnView?.scrollTop ?? 0) : 0;
    if (!returnGameId) setRestorePending(false);
  }, [restorePending, showInitialSpinner, returnGameId, returnView]);

  const openGame = (appId: string) => {
    history.replace(history.location.pathname, {
      ...history.location.state,
      sentinelLibraryView: { appId, scrollTop: gridRef.current?.parentElement?.scrollTop ?? 0 }
    });
    Navigation.Navigate(`/sentinel/games/${appId}`);
  };

  return (
    <div style={{ ...styles.wrapper, marginInline: 0 }}>
      <style>{libraryStyles}</style>
      {(isSyncRunning || (isSyncError && !isFailureDismissed)) && (
        <div
          className={`sentinel-library-sync${isSyncError ? ' sentinel-library-sync--error' : ''}`}
          aria-live='polite'
          aria-busy={isSyncRunning}
        >
          <div className='sentinel-library-sync-meta'>
            <span>{syncMessage}</span>
            <span>{syncCount}</span>
          </div>
        </div>
      )}
      <div className='sentinel-library-scroll'>
        {!showInitialSpinner && !showEmptyState && (
          <div className='sentinel-library-toolbar'>
            <DialogHeader className='sentinel-library-header'>Library</DialogHeader>
            <Focusable className='sentinel-library-sort' flow-children='right' role='group' aria-label='Sort games'>
              {SORT_OPTIONS.map(({ value, label, icon: Icon }) => (
                <Focusable
                  key={value}
                  className='sentinel-library-sort-button'
                  focusClassName='sentinel-library-sort-button-focus'
                  noFocusRing
                  role='button'
                  title={label}
                  aria-label={label}
                  aria-pressed={sort === value}
                  onActivate={() => handleSortChange(value)}
                >
                  <Icon size={20} aria-hidden='true' />
                </Focusable>
              ))}
            </Focusable>
          </div>
        )}
        <ScrollPanel {...{ fnScrollIntoViewHandler: restorePending && returnGameId ? () => true : undefined }}>
          {showInitialSpinner ? (
            <div className='sentinel-library-loader' aria-busy='true'>
              <LoadingSpinner size='48px' />
            </div>
          ) : showEmptyState ? (
            <EmptyState
              variant='library'
              label={isSyncError ? 'Game metadata could not be loaded' : 'No games found'}
              buttonText='Go to Settings'
              buttonClick={() => Navigation.Navigate('/sentinel/settings')}
            />
          ) : (
            <>
              <Focusable className='sentinel-library-grid' ref={gridRef} autoFocus={!returnGameId}>
                {visibleGames.map((game) => {
                  const progress = computeProgress(game.Achievement.List);
                  const isRefreshing = refreshingGameIds.includes(game.AppID);
                  return (
                    <LibraryImage
                      key={game.AppID}
                      steamCard
                      autoFocus={game.AppID === returnGameId}
                      onGamepadFocus={
                        restorePending && game.AppID === returnGameId
                          ? () => {
                              const scroller = gridRef.current?.parentElement;
                              if (scroller) scroller.scrollTop = returnView?.scrollTop ?? 0;
                              setRestorePending(false);
                            }
                          : undefined
                      }
                      src={game.PortraitImage}
                      fallbackSrc={game.FallbackPortraitImage}
                      alt={game.Name}
                      name={game.Name}
                      progress={progress}
                      isRefreshing={isRefreshing}
                      featuredContent={
                        game === featured?.game ? (
                          <LatestUnlockCard game={game} achievement={featured.achievement} progress={progress} />
                        ) : undefined
                      }
                      onActivate={() => openGame(game.AppID)}
                      onOpenContextMenu={(parent) => void openGameContextMenu(game.AppID, parent)}
                    />
                  );
                })}
              </Focusable>
            </>
          )}
        </ScrollPanel>
      </div>
    </div>
  );
};

export default LibraryPage;
