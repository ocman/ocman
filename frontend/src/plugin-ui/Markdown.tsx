import { MarkdownContent } from '../components/assistant/MarkdownText';
import '../components/AssistantThread.css';

/** Shared host prose rendering, without link-preview strips. */
export function Markdown({ text }: { text: string }) {
  return <div className="oc-md"><MarkdownContent text={text} /></div>;
}
