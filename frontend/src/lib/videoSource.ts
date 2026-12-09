import { imageSource } from './imageSource';

/** Whether a MIME type (as carried in an embed's title) names a video. */
export function isVideoType(type: string | undefined): boolean {
  return /^video\/[\w.+-]+$/i.test(type?.trim() ?? '');
}

/** Whether src may load in a player: same-origin only, as the app CSP allows. */
export function isPlayableVideoSource(src: string | undefined): src is string {
  return !!src && imageSource(src) === 'local';
}
