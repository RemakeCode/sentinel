import type { FC } from 'react';
import { motion, type Variants } from 'framer-motion';
import type { achievement } from '@wa/sentinel/backend/steam/models';
import { formatFeaturedUnlockTime } from '@/shared/utils';

const itemVariants: Variants = {
  hidden: { opacity: 0, y: 15 },
  visible: {
    opacity: 1,
    y: 0,
    transition: {
      duration: 0.3,
      ease: 'easeOut'
    }
  }
};

export type AchievementListItemProps = {
  ach: achievement;
};


export const AchievementListItem: FC<AchievementListItemProps> = ({ ach }) => {
  const currentAch = (ach as any).CurrentAch;
  const earned = currentAch?.earned;
  const hasProgress = (currentAch?.max_progress || 0) > 1;
  const progress = currentAch?.progress || 0;
  const maxProgress = currentAch?.max_progress || 1;
  const displayProgress = earned && progress !== maxProgress ? progress + 1 : progress;
  const isRare = Boolean(earned && ach.IsRare);
  const isHiddenLocked = ach.Hidden === 1 && !earned;

  return (
    <motion.li className='game-details-ach-item' variants={itemVariants}>
      <div className={`game-details-ach-icon${isRare ? ' game-details-ach-icon-rare' : ''}`}>
        <img src={ach.Icon} alt={ach.DisplayName} width={80} height={80} />
      </div>
      <div className='game-details-ach-info'>
        <span className='game-details-ach-title'>{ach.DisplayName}</span>
        <span className='game-details-ach-desc'>
          <span className={isHiddenLocked ? 'blur' : ''}>{ach.Description || ''}</span>
        </span>
        {hasProgress && (
          <div className='game-details-ach-progress'>
            <progress value={displayProgress} max={maxProgress} />
            <span className='game-details-ach-progress-text'>
              {displayProgress} / {maxProgress}
            </span>
          </div>
        )}
      </div>
      <div className='game-details-ach-meta'>
        <div className='game-details-ach-unlocktime'>
          {currentAch?.earned_time ? formatFeaturedUnlockTime(currentAch.earned_time) : 'Locked'}
        </div>
        {typeof ach.GlobalPercentage === 'number' && (
          <div className='game-details-ach-global-percent fade-in'>{ach.GlobalPercentage}% of players have this</div>
        )}
      </div>
    </motion.li>
  );
};
