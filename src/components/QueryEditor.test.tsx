import React, { useState } from 'react';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryEditor } from './QueryEditor';
import { MyQuery } from '../types';

jest.mock('@grafana/runtime', () => ({
  getTemplateSrv: () => ({ getVariables: () => [], replace: (value: string) => value }),
}));
jest.mock('./TagsKVEditor', () => ({ TagsKVEditor: () => null }));
jest.mock('@grafana/ui', () => ({
  InlineField: ({ children }: any) => <div>{children}</div>,
  Stack: ({ children }: any) => <div>{children}</div>,
  MultiSelect: () => null,
  Select: ({ placeholder, value, options, onChange }: any) => (
    <select aria-label={placeholder} value={value || ''} onChange={(e) => onChange({ value: e.target.value })}>
      <option value="" />
      {options.map((option: any) => <option key={option.value} value={option.value}>{option.label}</option>)}
    </select>
  ),
}));

function setup(calcMethod?: string) {
  let resolve!: (options: Array<{ text: string; value: string }>) => void;
  const aggregations = new Promise<Array<{ text: string; value: string }>>((done) => { resolve = done; });
  const datasource = {
    getResource: jest.fn((path: string) => path === '/aggregations' ? aggregations : Promise.resolve(
      path === '/projects' ? [{ text: 'Old project', value: 'old' }, { text: 'New project', value: 'new' }] : []
    )),
  };
  const onChange = jest.fn();
  const onRunQuery = jest.fn();
  function Editor() {
    const [query, setQuery] = useState<MyQuery>({ refId: 'A', projectId: 'old', calcMethod });
    return <QueryEditor {...({ query, datasource, onRunQuery, onChange: (next: MyQuery) => {
      onChange(next);
      setQuery(next);
    } } as any)} />;
  }
  const view = render(<Editor />);
  return { ...view, resolve, onChange, onRunQuery };
}

test('a late default aggregation preserves edited fields and runs the updated query', async () => {
  const { resolve, onChange, onRunQuery } = setup();
  await screen.findByRole('option', { name: 'New project' });
  expect(onRunQuery).not.toHaveBeenCalled();
  fireEvent.change(screen.getByRole('combobox', { name: '选择项目' }), { target: { value: 'new' } });
  expect(onRunQuery).toHaveBeenCalledTimes(1);
  await act(async () => resolve([{ text: 'Average(默认)', value: 'avg' }]));
  await waitFor(() => expect(onChange).toHaveBeenLastCalledWith(expect.objectContaining({ projectId: 'new', calcMethod: 'avg' })));
  expect(onRunQuery).toHaveBeenCalledTimes(2);
});

test('a saved aggregation is not replaced or automatically rerun on mount', async () => {
  const { resolve, onChange, onRunQuery } = setup('raw');
  await act(async () => resolve([{ text: 'Average(默认)', value: 'avg' }]));
  expect(onChange).not.toHaveBeenCalled();
  expect(onRunQuery).not.toHaveBeenCalled();
});

test('an aggregation response after unmount does not change or run the query', async () => {
  const { resolve, onChange, onRunQuery, unmount } = setup();
  unmount();
  await act(async () => resolve([{ text: 'Average(默认)', value: 'avg' }]));
  expect(onChange).not.toHaveBeenCalled();
  expect(onRunQuery).not.toHaveBeenCalled();
});
