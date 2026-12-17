import { createPortal } from 'react-dom';
import { useActivityModal } from '../lib/useActivityModal';
import { Modal } from './Modal';
import { ModalHeader } from './ModalHeader';
import { Tabs, TabsContent, TabsList, TabsTrigger } from './Tabs';
import { lazyComponent } from './lazyComponent';
import './ActivityNavigation.css';

const BackgroundTasks = lazyComponent<{ inModal?: boolean }>(() => import('../pages/BackgroundTasks').then((m) => m.BackgroundTasks));
const ResourceViewer = lazyComponent<{ inModal?: boolean }>(() => import('./ResourceViewer').then(m => m.ResourceViewer), 'Loading resources…', 'activity-resources');

export function ActivityModal() {
  const { tab, setTab, close } = useActivityModal();
  if (tab !== 'tasks' && tab !== 'resources') return null;
  return createPortal(<Modal label="Activity" onClose={close}>
    <div className="activity-modal">
      <ModalHeader title="Activity" onClose={close} closeLabel="Close activity" />
      <Tabs className="activity-tabs" value={tab} onValueChange={setTab}>
        <TabsList aria-label="Activity views">
          <TabsTrigger value="resources">Resources</TabsTrigger>
          <TabsTrigger value="tasks">Background tasks</TabsTrigger>
        </TabsList>
        <TabsContent value="tasks"><BackgroundTasks inModal /></TabsContent>
        <TabsContent value="resources"><ResourceViewer inModal /></TabsContent>
      </Tabs>
    </div>
  </Modal>, document.body);
}
