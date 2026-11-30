import { ExploreLinksContext } from '../../lib/exploreLinks';
import { sessionSkillFiles } from '../../lib/api.skillFiles';
import { FileExplorerModal } from '../ExploreModal';

export function SkillExplorer({ sessionId, platform, name, onClose }: {
  sessionId: string; platform: string; name: string; onClose: () => void;
}) {
  return (
    <ExploreLinksContext.Provider value={false}>
      <FileExplorerModal title={`@${name}`} scope={JSON.stringify([sessionId, platform, name])} initialFile="SKILL.md" onClose={onClose} loadInitialWithoutList
        loadList={async signal => {
          const { list } = await sessionSkillFiles(sessionId, platform, name, undefined, signal);
          if (!list) throw new Error('Skill files are unavailable.');
          return list;
        }}
        loadFile={async (path, signal) => {
          const { file } = await sessionSkillFiles(sessionId, platform, name, path, signal);
          if (!file) throw new Error('The skill file is unavailable.');
          return file;
        }} />
    </ExploreLinksContext.Provider>
  );
}
