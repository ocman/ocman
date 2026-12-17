import { createContext, useContext, useMemo, useState, type ReactNode } from 'react';
import type { SlashCommand } from '../../lib/api.types';
import { conversationURLs } from '../../lib/conversationPreviewLinks';
import { PreviewSessionContext } from '../../lib/previews';
import { Button } from '../Control';
import { MarkdownPreviewLink } from '../MarkdownPreviewLink';
import { lazyComponent } from '../lazyComponent';
import { SessionReferenceText } from './SessionReference';

const SkillExplorer = lazyComponent(() => import('./SkillExplorer').then(m => m.SkillExplorer), 'Loading skill files…');
const SkillContext = createContext<{ names: ReadonlySet<string>; open: (name: string) => void } | null>(null);

export function SkillMentions({ sessionId, platform, commands, children }: {
  sessionId: string; platform: string; commands: SlashCommand[]; children: ReactNode;
}) {
  const [skill, setSkill] = useState<string | null>(null);
  const context = useMemo(() => ({
    names: new Set(commands.filter(cmd => cmd.source === 'skill' && cmd.hasSkillFiles).map(cmd => cmd.name)),
    open: setSkill,
  }), [commands]);
  return (
    <SkillContext.Provider value={context}>
      {children}
      {skill && <SkillExplorer key={skill} sessionId={sessionId} platform={platform} name={skill} onClose={() => setSkill(null)} />}
    </SkillContext.Provider>
  );
}

export function SkillMentionText({ text }: { text: string }) {
  const skills = useContext(SkillContext);
  const sessionLinks = Boolean(useContext(PreviewSessionContext));
  // Slash commands expanded to skill prompts start with @<id>, followed by
  // optional arguments. Filenames, unknown mentions and command names stay plain.
  const mention = /^@(\S+)/.exec(text);
  return <span style={{ whiteSpace: 'pre-wrap' }}>{skills && mention && skills.names.has(mention[1])
    ? <><Button type="button" variant="link" size="compact" aria-haspopup="dialog" onClick={() => skills.open(mention[1])}>{mention[0]}</Button>{linkedText(text.slice(mention[0].length), sessionLinks)}</>
    : linkedText(text, sessionLinks)}</span>;
}

function linkedText(text: string, sessionLinks: boolean): ReactNode {
  const parts: ReactNode[] = [];
  let end = 0;
  for (const { href, index } of conversationURLs(text)) {
    parts.push(<SessionReferenceText key={`text-${end}`} text={text.slice(end, index)} enabled={sessionLinks} />,
      <MarkdownPreviewLink key={index} href={href} target="_blank" rel="noopener noreferrer">{href}</MarkdownPreviewLink>);
    end = index + href.length;
  }
  return [...parts, <SessionReferenceText key={`text-${end}`} text={text.slice(end)} enabled={sessionLinks} />];
}
