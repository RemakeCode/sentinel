import './dashboard.scss';
import type { CSSProperties, FC } from 'react';
import { useMemo } from 'react';
import { motion, type Variants } from 'framer-motion';

import { ArrowDown, ArrowUp, Clock, Gamepad2, Percent, Settings } from 'lucide-react';
import { Link } from 'react-router';
import EmptyState from '@/shared/components/empty-state';
import { computeProgress } from '@/shared/utils';
import { useGames } from '@/shared/context/games-context';
import { useUpdate } from '@/shared/context/update-context';
import logo from '@/assets/images/sentinel.webp';
import missingCover from '@/assets/images/missing-cover.png';
import { HeaderPortal } from '@/shared/components/header/header';
import { LibrarySort } from '@wa/sentinel/backend/steam';

const formatFeaturedUnlockTime = (timestamp: number): string => {
  const tsSeconds = timestamp > Math.floor(Date.now() / 1000) ? Math.floor(timestamp / 1000) : timestamp;
  const date = new Date(tsSeconds * 1000);
  const day = String(date.getDate()).padStart(2, '0');
  const month = date.toLocaleString('en-US', { month: 'short' });
  const year = date.getFullYear();
  const time = date.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
  return `${day} ${month}, ${year} · ${time}`;
};

const SORT_OPTIONS = [
  { value: LibrarySort.LibrarySortLatestUnlock, label: 'Latest unlock', icon: Clock },
  { value: LibrarySort.LibrarySortNameAsc, label: 'A–Z', icon: ArrowUp },
  { value: LibrarySort.LibrarySortNameDesc, label: 'Z–A', icon: ArrowDown },
  { value: LibrarySort.LibrarySortCompletionDesc, label: 'Completion %', icon: Percent }
] as const;

const containerVariants = {
  hidden: { opacity: 0 },
  visible: {
    opacity: 1,
    transition: {
      staggerChildren: 0.03
    }
  }
};

const itemVariants: Variants = {
  hidden: { opacity: 0, y: 10, scale: 0.98 },
  visible: {
    opacity: 1,
    y: 0,
    scale: 1,
    transition: {
      duration: 0.3,
      ease: 'easeOut'
    }
  }
};

const Dashboard: FC = () => {
  const { release } = useUpdate();
  const { games, latestUnlock, sort, setSort, loading, syncStatus, isRefreshingGame } = useGames();
  const showLoader = loading || (syncStatus.State === 'running' && games.length === 0);
  const featured = useMemo(() => {
    if (!latestUnlock || latestUnlock.latestUnlock <= 0) return null;

    const game = games.find((candidate) => candidate?.AppID === latestUnlock.appId);
    const achievement = game?.Achievement.List?.find(
      (item) => item?.CurrentAch?.earned && item.CurrentAch.earned_time === latestUnlock.latestUnlock
    );
    return game && achievement
      ? { game, achievement, progress: computeProgress(game.Achievement.List), timestamp: latestUnlock.latestUnlock }
      : null;
  }, [games, latestUnlock]);

  return (
    <main className='full-layout'>
      <HeaderPortal>
        <div className='logo'>
          <img src={logo} alt='sentinel logo' width='50px' height='50px' />
          <div className='logo-text'>
            <h3 className='logo-text-label'>Sentinel</h3>
            <div className='logo-text-meta'>An achievement watcher</div>
          </div>
        </div>
        <Link
          to='/settings/general'
          preventScrollReset
          className='header-icon'
          aria-label={release ? 'Settings, update available' : 'Settings'}
        >
          <Settings />
          {release && <span className='header-update-dot' aria-hidden='true' />}
        </Link>
      </HeaderPortal>
      <section className='page-content'>
        <div className='desktop-page-intro'>
          <span className='desktop-page-intro-eyebrow'>Your collection</span>
          <h1>Library</h1>
          <p>See your progress, pick up where you left off, and explore achievements.</p>
        </div>
        <div className='dashboard-section-header'>
          <Gamepad2 aria-hidden='true' />
          <h2>Games</h2>
          <span className='dashboard-game-count' aria-label={`${games.length} games`}>
            {games.length}
          </span>
          <div className='dashboard-sort' role='group' aria-label='Sort games'>
            {SORT_OPTIONS.map(({ value, label, icon: Icon }) => (
              <button
                type='button'
                key={value}
                className={sort === value ? 'active' : ''}
                onClick={() => setSort(value)}
                title={label}
                aria-label={label}
                aria-pressed={sort === value}
              >
                <Icon size={20} aria-hidden='true' />
              </button>
            ))}
          </div>
        </div>

        {showLoader ? (
          <div className='dashboard-loader' aria-busy='true' data-spinner='large' />
        ) : games.length === 0 ? (
          <EmptyState
            message={syncStatus.State === 'error' ? 'Game metadata could not be loaded.' : 'No games detected yet'}
            description={syncStatus.State === 'error'
              ? 'Check the sync error message for details.'
              : 'Games appear here when Sentinel detects achievement data. Check your configured paths if a game is missing.'}
            icon={<Gamepad2 />}
            action={syncStatus.State !== 'error' ? (
              <Link to='/settings/general' preventScrollReset className='button outline'>
                <Settings size={18} /> Open settings
              </Link>
            ) : undefined}
          />
        ) : (
          <motion.div className='games-container' variants={containerVariants} initial='hidden' animate='visible'>
            {featured && (
              <motion.div
                variants={itemVariants}
                className={`games-item-featured ${isRefreshingGame(featured.game.AppID) ? 'is-refreshing' : ''}`}
                style={{ '--custom-contextmenu': 'game-card-menu', '--custom-contextmenu-data': JSON.stringify({ appId: featured.game.AppID }) } as CSSProperties}
              >
                <Link
                  className='games-item-featured-card card'
                  to={`/game/${featured.game.AppID}`}
                  preventScrollReset
                  state={{ game: featured.game }}
                  aria-label={`Open ${featured.game.Name} achievements, ${featured.progress}% complete`}
                >
                  <div className='games-item-featured-art'>
                    <img src={featured.game.HeaderImage || missingCover} alt='' onError={(event) => { event.currentTarget.src = missingCover; }} />
                    <span className='badge'>Latest unlock</span>
                  </div>
                  <div className='games-item-featured-footer'>
                    <div className='games-item-featured-info'>
                      <div className='games-item-featured-meta'>
                        <div className='games-item-featured-achievement'>{featured.achievement.DisplayName}</div>
                        <code className='games-item-featured-time'>{formatFeaturedUnlockTime(featured.timestamp)}</code>
                      </div>
                      <strong className='games-item-featured-progress'>{featured.progress}%</strong>
                    </div>
                    <progress value={featured.progress} max={100} aria-label={`${featured.game.Name} completion`} />
                  </div>
                </Link>
                {isRefreshingGame(featured.game.AppID) && (
                  <div className='games-item-refreshing' aria-live='polite' aria-busy='true' data-spinner='small'>
                    <span>Refreshing...</span>
                  </div>
                )}
              </motion.div>
            )}
            {games.map((game, idx) => {
              if (!game || game.AppID === featured?.game.AppID) {
                return null;
              }

              const progress = computeProgress(game?.Achievement.List);
              const isRefreshing = isRefreshingGame(game.AppID);

              return (
                <motion.div key={game.AppID || `${game.Name}#${idx}`} variants={itemVariants} className='games-item'>
                  <div
                    className={`games-item-shell ${isRefreshing ? 'is-refreshing' : ''}`}
                    style={
                      {
                        '--custom-contextmenu': 'game-card-menu',
                        '--custom-contextmenu-data': JSON.stringify({ appId: game.AppID })
                      } as CSSProperties
                    }
                  >
                    <Link
                      to={`/game/${game.AppID}`}
                      preventScrollReset
                      state={{ game, idx }}
                      className='games-item-link'
                      aria-label={`Open ${game.Name} achievements, ${progress}% complete`}
                    >
                      <div className='games-item-card card'>
                        <div className='games-item-cover'>
                          <img
                            src={game.PortraitImage}
                            alt={game.Name || ''}
                            onError={(e) => {
                              e.currentTarget.src = missingCover;
                            }}
                          />
                          <div className='games-item-overlay'>
                            <div className='games-item-title'>{game.Name}</div>
                          </div>
                        </div>
                        <div className='games-item-content'>
                          <div className='games-item-meta'>
                            {progress}%
                          </div>
                          <progress value={progress} max={100} aria-label={`${game.Name} completion`} />
                        </div>
                      </div>
                    </Link>
                    {isRefreshing && (
                      <div className='games-item-refreshing' aria-live='polite' aria-busy='true' data-spinner='small'>
                        <span>Refreshing...</span>
                      </div>
                    )}
                  </div>
                </motion.div>
              );
            })}
          </motion.div>
        )}
      </section>
    </main>
  );
};

export default Dashboard;
