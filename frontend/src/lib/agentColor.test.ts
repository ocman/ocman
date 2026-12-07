import { describe, expect, it } from 'vitest';
import type { AgentInfo } from './api';
import { agentColor } from './agentColor';

describe('agentColor', () => {
  describe('fallbacks (no agents loaded)', () => {
    it('returns dimmed color for empty name', () => {
      expect(agentColor('')).toBe('var(--text-dim)');
    });

  });

  describe('with agents loaded from /agent API', () => {
    const agents: AgentInfo[] = [
      { name: 'build', color: '#ff6b6b' },
      { name: 'plan', color: 'primary' },
      { name: 'review', color: 'success' },
      { name: 'audit', color: 'error' },
      { name: 'info-agent', color: 'info' },
      { name: 'no-color' },
      { name: 'blank-color', color: '   ' },
      { name: 'upper-theme', color: 'SUCCESS' },
      { name: 'short-hex', color: '#abc' },
      { name: 'hex-alpha', color: '#12345678' },
    ];

    it('supports 3- and 8-digit hex values', () => {
      expect(agentColor('short-hex', agents)).toBe('#abc');
      expect(agentColor('hex-alpha', agents)).toBe('#12345678');
    });

    it('matches theme names case-insensitively', () => {
      expect(agentColor('upper-theme', agents)).toBe('var(--accent2)');
    });

    it('treats whitespace-only colors as missing', () => {
      // `blank-color` has `"   "`; should behave like no color was set.
      expect(agentColor('blank-color', agents)).toMatch(/^var\(--/);
    });

    it('returns unknown color strings verbatim so custom values still work', () => {
      const customAgents: AgentInfo[] = [
        { name: 'themed', color: 'var(--my-custom-token)' },
        { name: 'rgb', color: 'rgb(10, 20, 30)' },
      ];
      expect(agentColor('themed', customAgents)).toBe('var(--my-custom-token)');
      expect(agentColor('rgb', customAgents)).toBe('rgb(10, 20, 30)');
    });

  });
});
