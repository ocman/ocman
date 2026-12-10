// @vitest-environment jsdom
import { act, render, screen } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { HeaderProvider } from './HeaderProvider';
import { useHeaderValue, useSetHeaderInfo } from './headerContext';

describe('HeaderProvider', () => {
  it('does not re-render setter-only consumers when header info updates', () => {
    let setterRenders = 0;
    let valueRenders = 0;
    let setInfo!: ReturnType<typeof useSetHeaderInfo>;

    function SetterConsumer() {
      setterRenders++;
      setInfo = useSetHeaderInfo();
      return null;
    }

    function ValueConsumer() {
      valueRenders++;
      const info = useHeaderValue();
      return <div data-testid="title">{info.sessionTitle ?? 'none'}</div>;
    }

    render(
      <HeaderProvider>
        <SetterConsumer />
        <ValueConsumer />
      </HeaderProvider>,
    );

    expect(setterRenders).toBe(1);
    expect(valueRenders).toBe(1);
    expect(screen.getByTestId('title')).toHaveTextContent('none');

    act(() => {
      setInfo({ sessionId: 's1', sessionTitle: 'Updated' });
    });

    expect(screen.getByTestId('title')).toHaveTextContent('Updated');
    expect(valueRenders).toBe(2);
    expect(setterRenders).toBe(1);
  });
});
