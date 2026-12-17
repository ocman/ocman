import { isOcmanSessionId, sessionReferencePath, sessionReferences } from '../../lib/sessionReferences';

type MarkdownNode = { type: string; value?: string; children?: MarkdownNode[]; url?: string; data?: { hProperties: Record<string, string> } };
const reference = (id: string, child: MarkdownNode): MarkdownNode => ({
  type: 'link', url: sessionReferencePath(id), children: [child],
  data: { hProperties: { 'data-ocman-session-reference': id } },
});

export function remarkSessionReferences() {
  function transform(node: MarkdownNode) {
    if (!node.children || node.type === 'link' || node.type === 'linkReference') return;
    node.children = node.children.flatMap((child): MarkdownNode[] => {
      const text = child.value ?? '';
      if (child.type === 'inlineCode' && isOcmanSessionId(text)) return [reference(text, child)];
      if (child.type !== 'text') { transform(child); return [child]; }
      const parts: MarkdownNode[] = [];
      let end = 0;
      for (const { id, index } of sessionReferences(text)) {
        parts.push({ type: 'text', value: text.slice(end, index) }, reference(id, { type: 'text', value: id }));
        end = index + id.length;
      }
      return end ? [...parts, { type: 'text', value: text.slice(end) }] : [child];
    });
  }
  return transform;
}
