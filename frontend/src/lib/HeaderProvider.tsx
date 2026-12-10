import { useState, type ReactNode } from 'react';
import { HeaderSetterContext, HeaderValueContext, type HeaderInfo } from './headerContext';

export function HeaderProvider({ children }: { children: ReactNode }) {
  const [info, setInfo] = useState<HeaderInfo>({});
  return (
    <HeaderSetterContext.Provider value={setInfo}>
      <HeaderValueContext.Provider value={info}>
        {children}
      </HeaderValueContext.Provider>
    </HeaderSetterContext.Provider>
  );
}
