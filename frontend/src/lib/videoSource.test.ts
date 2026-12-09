// @vitest-environment jsdom
import { expect, it } from 'vitest';
import { isPlayableVideoSource, isVideoType } from './videoSource';

it('recognizes video MIME types only', () => {
  expect(isVideoType('video/mp4')).toBe(true);
  expect(isVideoType(' video/quicktime ')).toBe(true);
  expect(isVideoType('VIDEO/WEBM')).toBe(true);
  expect(isVideoType('image/png')).toBe(false);
  expect(isVideoType('video/')).toBe(false);
  expect(isVideoType('video/mp4 extra')).toBe(false);
  expect(isVideoType(undefined)).toBe(false);
});

it('plays only same-origin sources', () => {
  expect(isPlayableVideoSource('/api/file/token')).toBe(true);
  expect(isPlayableVideoSource(`${window.location.origin}/api/file/token`)).toBe(true);
  expect(isPlayableVideoSource('https://cdn.example/clip.mp4')).toBe(false);
  expect(isPlayableVideoSource('data:video/mp4;base64,AAAA')).toBe(false);
  expect(isPlayableVideoSource('javascript:alert(1)')).toBe(false);
  expect(isPlayableVideoSource(undefined)).toBe(false);
  expect(isPlayableVideoSource('')).toBe(false);
});
