import { createContext } from 'react';

// Only live conversation threads (wrapped by OcmanRuntimeProvider) opt into
// interpreting internal `@since:<ms>` reasoning duration markers. Shared
// Markdown surfaces (artifacts, inbox, etc.) preserve literal text unchanged.
export const LiveReasoningContext = createContext(false);
