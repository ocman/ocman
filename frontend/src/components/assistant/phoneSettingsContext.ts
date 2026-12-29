import { createContext } from 'react';

/**
 * Where controls owned by the session page put their row in the phone settings
 * sheet. The controls stay mounted in the toolbar, so closing the sheet keeps
 * their state and their pickers open. Null outside the phone composer.
 */
export interface PhoneSettingsSlots {
  permission: HTMLElement | null;
  autoApprove: HTMLElement | null;
  close: () => void;
}

export const PhoneSettingsContext = createContext<PhoneSettingsSlots | null>(null);
