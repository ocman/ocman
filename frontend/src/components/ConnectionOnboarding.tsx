import { useState, type ReactNode } from 'react';
import { useQuery } from '@tanstack/react-query';
import { fetchJSON } from '../lib/api.requests';
import { queryClient } from '../lib/queryClient';
import { useUiStore } from '../lib/uiStore';
import { Button, ButtonGroup } from './Control';
import { LoadingState } from './LoadingState';
import { Modal } from './Modal';
import { PageState } from './PageState';
import { OwnerConnectionSettings } from './PlatformConnectionSettings';
import styles from './PlatformConnections.module.css';

const statusKey = ['platform-onboarding', 'local'];

const tour = [
  { icon: 'folder2-open', title: 'Pick a project folder', text: 'Choose the directory where you want your agent to work. Each session belongs to a project, so you can find it again later.', example: '~/projects/bookshop' },
  { icon: 'chat-left-text', title: 'Start with a question', text: 'Check the selected account and model, then send a message. Try asking the agent to explain something before asking it to edit files.', example: 'Where does this app calculate shipping costs? Show me the relevant files.' },
  { icon: 'inbox', title: 'Follow up in Sessions', text: 'Open Sessions to see what’s running and what needs your input. Select a conversation to review the reply or give the agent another task.', example: 'How would you test free shipping on orders over $50?' },
];

function Welcome({ onStart }: { onStart: () => void }) {
  return <section className={styles.guide}>
    <img src="/favicon.svg" alt="" width={56} height={56} />
    <h1>Welcome to Ocman</h1>
    <p>Manage your coding agents in one place. See which sessions are running and which need your input.</p>
    <ol className={styles.overview}>
      <li><i className="bi bi-plug" aria-hidden="true" /><div><strong>Connect a platform</strong><span>Use an existing account or set up a separate one.</span></div></li>
      <li><i className="bi bi-folder2-open" aria-hidden="true" /><div><strong>Choose a project</strong><span>Open a folder and start your first session.</span></div></li>
      <li><i className="bi bi-compass" aria-hidden="true" /><div><strong>Optional tour</strong><span>Preview a session before you start.</span></div></li>
    </ol>
    <Button variant="accent" size="large" onClick={onStart}>Set up a platform <i className="bi bi-arrow-right" aria-hidden="true" /></Button>
  </section>;
}

function Walkthrough({ onFinish }: { onFinish: () => void }) {
  const [index, setIndex] = useState(0);
  const step = tour[index];
  const last = index === tour.length - 1;
  return <section className={styles.guide}>
    <i className={`bi bi-${step.icon}`} aria-hidden="true" />
    <div aria-live="polite">
      <span className={styles.progress}>Quick tour · {index + 1} of {tour.length}</span>
      <h2>{step.title}</h2>
      <p>{step.text}</p>
      <div className={styles.example}><strong>Example</strong>{step.example}</div>
    </div>
    <ButtonGroup label="Tour navigation">
      {index > 0 && <Button onClick={() => setIndex(index - 1)}>Back</Button>}
      {!last && <Button variant="ghost" onClick={onFinish}>End tour</Button>}
      <Button variant="accent" data-autofocus onClick={last ? onFinish : () => setIndex(index + 1)}>{last ? 'Choose a project' : 'Next'}</Button>
    </ButtonGroup>
  </section>;
}

export function ConnectionOnboarding({ children }: { children: ReactNode }) {
  const [stage, setStage] = useState<'welcome' | 'setup' | 'tour'>('welcome');
  const openProjectPalette = useUiStore(state => state.openProjectPalette);
  const status = useQuery({
    queryKey: statusKey,
    queryFn: ({ signal }) => fetchJSON<{ required: boolean }>('/api/platform-connections/onboarding?remoteId=local', signal),
    retry: false,
  }, queryClient);
  if (!status.data) {
    return status.error
      ? <PageState error title="Could not check platform setup" description={status.error.message} onRetry={() => void status.refetch()} />
      : <LoadingState>Checking platform setup…</LoadingState>;
  }
  if (!status.data.required && stage !== 'tour') return children;
  function finish() {
    setStage('welcome');
    openProjectPalette();
  }
  const labels = { welcome: 'Welcome to Ocman', setup: 'Set up platform connections', tour: 'Quick tour' };
  return <Modal key={stage} label={labels[stage]} canClose={stage === 'tour'} onClose={finish}
    dialogClassName={`oc-modal ${styles.onboarding}`} backdropTestId="platform-onboarding-backdrop">
    {stage === 'welcome' && <Welcome onStart={() => setStage('setup')} />}
    {stage === 'setup' && <OwnerConnectionSettings owner="local" onComplete={showTour => {
      queryClient.setQueryData(statusKey, { required: false });
      if (showTour) setStage('tour');
      else finish();
    }} />}
    {stage === 'tour' && <Walkthrough onFinish={finish} />}
  </Modal>;
}
