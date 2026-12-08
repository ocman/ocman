import { createContext } from 'react';
import type { ThreadMessageLike } from '@assistant-ui/react';
import type { Message } from '../../lib/api';

export const ReadingWindowContext = createContext<{
  source: readonly Message[];
  converted: readonly ThreadMessageLike[];
} | null>(null);
