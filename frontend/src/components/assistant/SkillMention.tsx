import { createContext, useContext, useMemo, useState, type ReactNode } from 'react';
import type { SlashCommand } from '../../lib/api.types';
import { Button } from '../Control';
import { lazyComponent } from '../lazyComponent';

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
  // Slash commands expanded to skill prompts start with @<id>, followed by
  // optional arguments. Filenames, unknown mentions and command names stay plain.
  const mention = /^@(\S+)/.exec(text);
  return <span style={{ whiteSpace: 'pre-wrap' }}>{skills && mention && skills.names.has(mention[1])
    ? <><Button type="button" variant="link" size="compact" aria-haspopup="dialog" onClick={() => skills.open(mention[1])}>{mention[0]}</Button>{text.slice(mention[0].length)}</>
    : text}</span>;
}
