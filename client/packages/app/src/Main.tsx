import './index.css';

import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';

import { App } from './app';

import { createConnectionEnv } from '@/features/connection';

const root = document.getElementById('root');
if (!root) throw new Error('missing #root');
const env = createConnectionEnv();
createRoot(root).render(
  <StrictMode>
    <App env={env} />
  </StrictMode>,
);
