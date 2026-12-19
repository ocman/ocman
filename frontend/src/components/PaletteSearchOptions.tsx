import type { RefObject } from 'react';
import { DropdownMenu, DropdownMenuCheckboxItem, DropdownMenuContent, DropdownMenuTrigger } from './DropdownMenu';
import { IconButton } from './IconButton';

export function PaletteSearchOptions({ checked, onChange, inputRef }: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  inputRef: RefObject<HTMLInputElement | null>;
}) {
  return (
    <DropdownMenu modal={false}>
      <DropdownMenuTrigger asChild>
        <IconButton label="Search options" icon="bi-sliders" variant="ghost" />
      </DropdownMenuTrigger>
      <DropdownMenuContent className="oc-cmd-search-options" onCloseAutoFocus={event => {
        event.preventDefault();
        inputRef.current?.focus();
      }}>
        <DropdownMenuCheckboxItem checked={checked} onCheckedChange={onChange}>
          Include plugin sessions
        </DropdownMenuCheckboxItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
