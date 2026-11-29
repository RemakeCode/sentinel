import type { achievement } from '@wa/sentinel/backend/steam/models';

/**
 * Computes the progress percentage based on earned achievements
 * @returns Progress percentage rounded to two decimal places
 * @param achievements
 */
export const computeProgress = (achievements: achievement[] | undefined): number => {
  if (!achievements?.length) return 0;

  const earnedCount = achievements.filter((ach) => ach?.CurrentAch.earned).length;

  return Math.round((earnedCount / achievements.length) * 100);
};

export const formatFeaturedUnlockTime = (timestamp: number): string => {
  const tsSeconds = timestamp > Math.floor(Date.now() / 1000) ? Math.floor(timestamp / 1000) : timestamp;
  const date = new Date(tsSeconds * 1000);
  const day = String(date.getDate()).padStart(2, '0');
  const month = date.toLocaleString('en-US', { month: 'short' });
  const year = date.getFullYear();
  const time = date.toLocaleTimeString([], { hour: 'numeric', minute: '2-digit' });
  return `${day} ${month}, ${year} · ${time}`;
};