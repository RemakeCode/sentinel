import { FC, ReactNode, useEffect, useMemo, useState } from 'react';
import {
  achievementListClasses,
  achievementPageClasses,
  DialogBody,
  DialogBodyText,
  DialogHeader,
  Focusable,
  joinClassNames,
  Marquee,
  ProgressBar,
  ScrollPanel,
  quickAccessControlsClasses
} from '@decky/ui';

import { LibraryImage } from '@/shared/components/library-image';
import { ASSET_URL, BASE_URL, Fetcher } from '@/shared/utils/fetcher';
import type { GameBasics } from '@/shared/types/_generated/sentinel/backend/steam/models';
import { decorateGames, type DeckyGameBasics } from '@/shared/utils/steamgrid';
import { computeProgress, unlockDate } from '@/shared/utils/utils';
import { styles } from '@/shared/styles';
import { rareAchievementGlowStyles } from '@/shared/rare-achievement-glow';
import { FaArrowDown, FaArrowUp, FaClock, FaHistory } from 'react-icons/fa';

type SortOption = 'name-asc' | 'name-desc' | 'time-newest' | 'time-oldest';

const fetcher = new Fetcher();
const SORT_STORAGE_KEY = 'sentinel.decky.achievements.sort';

const SORT_OPTIONS: { value: SortOption; icon: ReactNode }[] = [
  { value: 'name-asc', icon: <FaArrowUp size={20} /> },
  { value: 'name-desc', icon: <FaArrowDown size={20} /> },
  { value: 'time-newest', icon: <FaClock size={20} /> },
  { value: 'time-oldest', icon: <FaHistory size={20} /> }
];

function formatUnlockTime(timestamp: number | undefined): string {
  if (!timestamp) return 'Locked';
  return unlockDate(timestamp).toLocaleString();
}

//language=css
const achievementStyles = `
    .sentinel-achievement-tabs.sentinel-achievement-tabs { height: auto; }

    ${rareAchievementGlowStyles}

    .sentinel-achievement-scroll {
        padding-inline: 12px;
        box-sizing: border-box;
    }

    .sentinel-achievement-container {
        display: grid;
        grid-template-columns: minmax(200px, 300px) minmax(0, 1fr);
        align-items: start;
        gap: 24px;
        padding-inline: calc(2.8vw + 8px);
    }

    .sentinel-achievement-sidebar {
        position: sticky;
        top: 0;
        height: 100%;
        display: flex;
        flex-direction: column;
        gap: 12px;
    }

    .sentinel-achievement-sidebar-image {
        display: flex;
        padding: 0;
        width: 100%;
    }

    .sentinel-achievement-stats {
        background: rgba(255, 255, 255, 0.05);
        border: 1px solid rgba(255, 255, 255, 0.1);
        overflow: hidden;
        animation-name: fadeIn;
        animation-timing-function: ease-in;
        animation-duration: 300ms;
    }

    .sentinel-achievement-stat-summary {
        padding: 16px;
    }

    .sentinel-achievement-stat-topline {
        display: flex;
        justify-content: space-between;
        align-items: baseline;
        gap: 8px;
        margin-bottom: 8px;
    }

    .sentinel-achievement-stat-row {
        display: flex;
        justify-content: space-between;
        gap: 12px;
        padding: 12px 16px;
        border-top: 1px solid rgba(255, 255, 255, 0.1);
        color: #8b929a;
    }

    .sentinel-achievement-stat-value {
        color: #fff;
        font-weight: bold;
        font-variant-numeric: tabular-nums;
    }

    .sentinel-achievement-stat-topline .sentinel-achievement-stat-value {
        font-size: 26px;
    }

    .sentinel-achievement-stat-label {
        font-size: 12px;
        color: #8b929a;
        text-transform: uppercase;
    }

    .sentinel-achievement-header {
        display: flex;
        justify-content: space-between;
        align-items: center;
        position: sticky;
        top: 0;
        z-index: 5;
        padding: 16px;
        width: 100%;
        background: #000;
        box-sizing: border-box;
        border-radius: 4px;
        font-size: 24px;
    }

    .sentinel-achievement-sort-buttons {
        display: flex;
        gap: 16px;
    }

    .sentinel-achievement-sort-button {
        width: 30px;
        height: 30px;
        display: flex;
        align-items: center;
        justify-content: center;
        border-radius: 4px;
    }

    .sentinel-achievement-sort-button--active, .sentinel-achievement-sort-button--focus {
        background: var(--virtualmenu-accent);

        & svg {
            fill: #1b1b1b;
        }
    }


    .sentinel-achievement-subheader {
        background: inherit;
        width: 100%;
        margin-block-start: 16px;

        & + .sentinel-achievement-item {
            scroll-margin-top: 120px;
        }
    }

    .sentinel-achievement-item {
        display: flex;
        flex-direction: row;
        align-items: center;
        padding-inline: 8px;
        gap: 8px;
        scroll-margin-top: 70px;
    }

    .sentinel-achievement-item + .sentinel-achievement-item {
        margin-block-start: 8px;
    }

    .sentinel-achievement-icon-frame {
        position: relative;
        width: 60px;
        height: 60px;
        flex-shrink: 0;
        border-radius: 8px;
    }

    .sentinel-achievement-icon {
        width: 60px;
        height: 60px;
        border-radius: 6px;
    }

    .sentinel-achievement-meta {
        flex: 1;
    }

    .sentinel-achievement-hidden {
        filter: blur(4px);
        cursor: pointer;
        transition: filter 200ms linear;
    }

    .sentinel-achievement-state {
        display: flex;
        flex-direction: column;
        gap: 4px;

        & > .sentinel-achievement-progress-count {
            align-self: flex-end;
        }

        & [role="progressbar"], progress {
            width: 180px;
            background: #3d4450;
        }
    }
`;

const AchievementsPage: FC = () => {
  const appId = window.location.pathname.split('/games/')[1];

  const [game, setGame] = useState<DeckyGameBasics | null>(null);
  const [sortBy, setSortBy] = useState<SortOption>(() => {
    if (typeof window === 'undefined') {
      return 'name-asc';
    }

    const stored = window.localStorage.getItem(SORT_STORAGE_KEY);
    if (stored && SORT_OPTIONS.some((option) => option.value === stored)) {
      return stored as SortOption;
    }

    return 'name-asc';
  });
  const [revealedHidden, setRevealedHidden] = useState<Record<string, boolean>>({});

  useEffect(() => {
    const loadData = async () => {
      if (!appId) return;
      try {
        const [config, games] = await Promise.all([
          fetcher.get<{ decky?: { UseSteamGrid: boolean } }>(`${BASE_URL}/config`),
          fetcher.get<GameBasics[]>(`${BASE_URL}/games`)
        ]);
        const decorated = decorateGames(config, games);
        const found = decorated.find((g) => g.AppID === appId);
        setGame(found ?? null);
      } catch {
        setGame(null);
      }
    };
    loadData();
  }, [appId]);

  const stats = useMemo(() => {
    const list = game?.Achievement.List || [];
    const earned = list.filter((a) => a.CurrentAch?.earned).length;
    const hidden = list.filter((a) => a.Hidden === 1);
    const hiddenEarned = hidden.filter((a) => a.CurrentAch?.earned).length;
    const visible = list.filter((a) => a.Hidden !== 1);
    const visibleEarned = visible.filter((a) => a.CurrentAch?.earned).length;
    return {
      percentage: computeProgress(list),
      achievedCount: earned,
      totalCount: list.length,
      hiddenEarned,
      hiddenTotal: hidden.length,
      visibleEarned,
      visibleTotal: visible.length
    };
  }, [game?.Achievement.List]);

  const { sortedUnlocked, sortedLocked } = useMemo(() => {
    const list = [...(game?.Achievement.List || [])];
    const sorted = list.sort((a, b) => {
      const aTime = a.CurrentAch?.earned_time || 0;
      const bTime = b.CurrentAch?.earned_time || 0;
      switch (sortBy) {
        case 'name-asc':
          return (a.DisplayName || '').localeCompare(b.DisplayName || '');
        case 'name-desc':
          return (b.DisplayName || '').localeCompare(a.DisplayName || '');
        case 'time-newest':
          return bTime - aTime;
        case 'time-oldest':
          return aTime - bTime;
        default:
          return 0;
      }
    });
    return {
      sortedUnlocked: sorted.filter((a) => a.CurrentAch?.earned),
      sortedLocked: sorted.filter((a) => !a.CurrentAch?.earned)
    };
  }, [game?.Achievement.List, sortBy]);

  const handleSortChange = (option: SortOption) => {
    if (option === sortBy) {
      const opposite: Record<SortOption, SortOption> = {
        'name-asc': 'name-desc',
        'name-desc': 'name-asc',
        'time-newest': 'time-oldest',
        'time-oldest': 'time-newest'
      };
      const nextSort = opposite[option];
      setSortBy(nextSort);
      window.localStorage.setItem(SORT_STORAGE_KEY, nextSort);
    } else {
      window.localStorage.setItem(SORT_STORAGE_KEY, option);
      setSortBy(option);
    }
  };

  if (!game) {
    return (
      <DialogBody style={styles.wrapper}>
        <DialogBodyText>Unable to locate achievement page</DialogBodyText>
      </DialogBody>
    );
  }

  return (
    <div style={{ ...styles.wrapper, marginInline: 0 }}>
      <style>{achievementStyles}</style>
      <div className='sentinel-achievement-container'>
        <div className='sentinel-achievement-sidebar'>
          <div className='sentinel-achievement-sidebar-image'>
            <LibraryImage src={game.PortraitImage} fallbackSrc={game.FallbackPortraitImage} alt={game.Name} />
          </div>
          <div className='sentinel-achievement-stats'>
            <div className='sentinel-achievement-stat-summary'>
              <div className='sentinel-achievement-stat-topline'>
                <strong className='sentinel-achievement-stat-value'>{stats.percentage}%</strong>
                <span className='sentinel-achievement-stat-label'>Complete</span>
              </div>
              <ProgressBar nProgress={stats.percentage} focusable={false} />
            </div>
            <div className='sentinel-achievement-stat-row'>
              <span>Unlocked</span>
              <span className='sentinel-achievement-stat-value'>
                {stats.achievedCount} / {stats.totalCount}
              </span>
            </div>
            <div className='sentinel-achievement-stat-row'>
              <span>Hidden</span>
              <span className='sentinel-achievement-stat-value'>
                {stats.hiddenEarned} / {stats.hiddenTotal}
              </span>
            </div>
            <div className='sentinel-achievement-stat-row'>
              <span>Visible</span>
              <span className='sentinel-achievement-stat-value'>
                {stats.visibleEarned} / {stats.visibleTotal}
              </span>
            </div>
          </div>
        </div>

        {/*//@ts-ignore-check*/}
        <ScrollPanel className='sentinel-achievement-scroll' style={styles.achList}>
          <div className={joinClassNames(quickAccessControlsClasses.PanelSectionTitle, 'sentinel-achievement-header')}>
            <Marquee>{game.Name}</Marquee>
            <Focusable flow-children='right' className='sentinel-achievement-sort-buttons'>
              {SORT_OPTIONS.map((opt) => (
                <Focusable
                  noFocusRing={true}
                  key={opt.value}
                  focusClassName={'sentinel-achievement-sort-button--focus'}
                  className={joinClassNames(
                    'sentinel-achievement-sort-button',
                    sortBy === opt.value ? 'sentinel-achievement-sort-button--active' : ''
                  )}
                  onActivate={() => handleSortChange(opt.value)}
                  title={opt.value.replace('-', ' ')}
                >
                  {opt.icon}
                </Focusable>
              ))}
            </Focusable>
          </div>
          <div className={joinClassNames(achievementPageClasses.AchievementTabs, 'sentinel-achievement-tabs')}>
            <div>
              {sortedUnlocked.length > 0 && (
                <>
                  <DialogHeader
                    className={joinClassNames(
                      quickAccessControlsClasses.PanelSectionTitle,
                      'sentinel-achievement-subheader'
                    )}
                  >
                    Unlocked Achievements({sortedUnlocked.length})
                  </DialogHeader>
                  {sortedUnlocked.map((ach, i) => {
                    const currentAch = ach.CurrentAch;
                    const hasProgress = (currentAch?.max_progress || 0) > 1;
                    const progress = currentAch?.progress || 0;
                    const maxProgress = currentAch?.max_progress || 1;
                    const isRare = Boolean(currentAch?.earned && ach.IsRare);

                    return (
                      <Focusable
                        key={`${ach.Name}#${i}`}
                        className={joinClassNames(
                          achievementListClasses.AchievementListItemBase,
                          'sentinel-achievement-item'
                        )}
                        onActivate={() => {}}
                      >
                        <div
                          className={joinClassNames(
                            'sentinel-achievement-icon-frame',
                            isRare ? 'sentinel-rare-achievement-glow' : ''
                          )}
                        >
                          <img
                            src={`${ASSET_URL}${ach.Icon}`}
                            alt={ach.DisplayName}
                            className='sentinel-achievement-icon'
                          />
                        </div>

                        <div className='sentinel-achievement-meta'>
                          <div className={achievementListClasses.Title}>{ach.DisplayName}</div>
                          <div className={joinClassNames(achievementListClasses.AchievementDescription)}>
                            {ach.Description || ''}
                          </div>
                          {typeof ach.GlobalPercentage === 'number' && (
                            <div
                              className={joinClassNames(
                                achievementListClasses.AchievementGlobalPercentage,
                                achievementListClasses.InBody
                              )}
                            >
                              {ach.GlobalPercentage}% of players have this
                            </div>
                          )}
                        </div>

                        <div className='sentinel-achievement-state'>
                          <div className={achievementListClasses.UnlockDate}>
                            Unlocked {formatUnlockTime(currentAch.earned_time)}
                          </div>

                          {hasProgress && (
                            <ProgressBar
                              nProgress={Math.round(
                                ((currentAch?.earned && progress !== maxProgress ? progress + 1 : progress) /
                                  maxProgress) *
                                  100
                              )}
                              focusable={false}
                            />
                          )}
                        </div>
                      </Focusable>
                    );
                  })}
                </>
              )}

              {sortedLocked.length > 0 && (
                <>
                  <DialogHeader
                    className={joinClassNames(
                      quickAccessControlsClasses.PanelSectionTitle,
                      'sentinel-achievement-subheader'
                    )}
                  >
                    Locked Achievements({sortedLocked.length})
                  </DialogHeader>
                  {sortedLocked.map((ach, i) => {
                    const currentAch = ach.CurrentAch;
                    const hasProgress = (currentAch?.max_progress || 0) > 1;
                    const progress = currentAch?.progress || 0;
                    const maxProgress = currentAch?.max_progress || 1;

                    return (
                      <Focusable
                        key={`${ach.Name}#${i}`}
                        className={joinClassNames(
                          achievementListClasses.AchievementListItemBase,
                          'sentinel-achievement-item'
                        )}
                        onActivate={() => {
                          if (ach.Hidden === 1) {
                            setRevealedHidden((prev) => ({ ...prev, [`${ach.Name}#${i}`]: true }));
                          }
                        }}
                        onBlur={() => {
                          if (ach.Hidden === 1) {
                            setRevealedHidden((prev) => ({ ...prev, [`${ach.Name}#${i}`]: false }));
                          }
                        }}
                      >
                        {ach.Icon ? (
                          <img
                            src={`${ASSET_URL}${ach.Icon}`}
                            alt={ach.DisplayName}
                            className='sentinel-achievement-icon sentinel-achievement-icon--locked'
                          />
                        ) : null}

                        <div className='sentinel-achievement-meta'>
                          <div className={achievementListClasses.Title}>{ach.DisplayName}</div>
                          <div
                            className={joinClassNames(
                              achievementListClasses.AchievementDescription,
                              ach.Hidden === 1 && !revealedHidden[`${ach.Name}#${i}`]
                                ? 'sentinel-achievement-hidden'
                                : ''
                            )}
                          >
                            {ach.Description || ''}
                          </div>
                          {typeof ach.GlobalPercentage === 'number' && (
                            <div
                              className={joinClassNames(
                                achievementListClasses.AchievementGlobalPercentage,
                                achievementListClasses.InBody
                              )}
                            >
                              {ach.GlobalPercentage}% of players have this
                            </div>
                          )}
                        </div>

                        <div className='sentinel-achievement-state'>
                          {hasProgress && (
                            <>
                              <div
                                className={joinClassNames(
                                  achievementListClasses.ProgressCount,
                                  'sentinel-achievement-progress-count'
                                )}
                              >
                                {currentAch?.earned && progress !== maxProgress ? progress + 1 : progress} /
                                {maxProgress}
                              </div>
                              <ProgressBar
                                nProgress={Math.round(
                                  ((currentAch?.earned && progress !== maxProgress ? progress + 1 : progress) /
                                    maxProgress) *
                                    100
                                )}
                                focusable={false}
                              />
                            </>
                          )}
                        </div>
                      </Focusable>
                    );
                  })}
                </>
              )}
            </div>
          </div>
        </ScrollPanel>
      </div>
    </div>
  );
};

export default AchievementsPage;
