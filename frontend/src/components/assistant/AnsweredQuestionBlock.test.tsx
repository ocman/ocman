// @vitest-environment jsdom
import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import type { QuestionItem } from '../../lib/questions';
import { AnsweredQuestionBlock } from './AnsweredQuestionBlock';

const question: QuestionItem = {
  question: 'Which checks?', header: 'Checks', multiple: true,
  options: [
    { label: 'Unit', description: 'Run unit tests.' },
    { label: 'Lint', description: 'Check code style.' },
    { label: 'Unit, Lint', description: 'Use the combined preset.' },
  ],
};

describe('answered question cards', () => {

  it.each(['Custom response\nwith another line', 'Unit, Custom response', 'Unit tests', 'Unit, '])('preserves custom answer %s without guessing descriptions', (answer) => {
    render(<AnsweredQuestionBlock questions={[question]} answers={[answer]} />);
    expect(screen.getByText(answer, { collapseWhitespace: false, trim: false })).toBeVisible();
    expect(screen.queryByText('Run unit tests.')).not.toBeInTheDocument();
    expect(screen.queryByText('Check code style.')).not.toBeInTheDocument();
  });

  it('does not invent a selected answer when history has fewer answers than questions', () => {
    const empty = { ...question, options: [{ label: '', description: 'Not selected.' }, ...question.options] };
    render(<AnsweredQuestionBlock questions={[empty]} answers={[]} />);
    expect(screen.getByText('No answer recorded')).toBeVisible();
    expect(screen.queryByText('Unit')).not.toBeInTheDocument();
    expect(screen.queryByText('Not selected.')).not.toBeInTheDocument();
  });

  it('ignores empty option labels when matching multi-select answers', () => {
    const empty = { ...question, options: [{ label: '', description: 'Not selected.' }, ...question.options] };
    render(<AnsweredQuestionBlock questions={[empty]} answers={['Lint, Unit']} />);
    expect(screen.getByText('Check code style.')).toBeVisible();
    expect(screen.getByText('Run unit tests.')).toBeVisible();
    expect(screen.queryByText('Not selected.')).not.toBeInTheDocument();
  });
});
