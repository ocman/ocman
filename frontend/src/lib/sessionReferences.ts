const ID = 'ocm_[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}';
const canonicalId = new RegExp(`^${ID}$`);
const standaloneId = new RegExp(`(?<![\\w/.-])${ID}(?![\\w/-]|\\.\\w)`, 'g');

export const isOcmanSessionId = (id: string) => canonicalId.test(id);
export const sessionReferencePath = (id: string) => `/session/${id}`;

export function* sessionReferences(text: string) {
  for (const match of text.matchAll(standaloneId)) yield { id: match[0], index: match.index };
}
