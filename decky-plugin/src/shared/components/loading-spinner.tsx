import { Spinner } from '@decky/ui';
import type { FC } from 'react';

//language=css
const spinnerStyles = `
  .sentinel-spinner-wrapper {
    display: flex;
    width: 100%;
    align-items: center;
    justify-content: center;
  }

  .sentinel-spinner-wrapper--fill {
    height: 70vh;
    width: 100vw;
  }
`;

interface LoadingSpinnerProps {
  className?: string;
  fill?: boolean;
  size?: string;
}

const LoadingSpinner: FC<LoadingSpinnerProps> = ({ className, fill = false, size = '24px' }) => (
  <>
    <style>{spinnerStyles}</style>
    <div className={`sentinel-spinner-wrapper${fill ? ' sentinel-spinner-wrapper--fill' : ''}${className ? ` ${className}` : ''}`}>
      <Spinner width={size} height={size} />
    </div>
  </>
);

export default LoadingSpinner;
