import * as React from "react";
import {
  Badge,
  Code,
  Table,
  Text,
} from "@mantine/core";
import type {
  RuntimeChildProcess,
  RuntimeGoroutineGroup,
  RuntimeThread,
} from "./runtime_client";
import { numberValue } from "./runtime_format";

type RuntimeTableColumn<T> = {
  header: string;
  render: (row: T, index: number) => React.ReactNode;
};

type RuntimeDataTableProps<T> = {
  rows: readonly T[];
  empty: string;
  minWidth: number;
  rowKey: (row: T, index: number) => string;
  columns: readonly RuntimeTableColumn<T>[];
};

function RuntimeDataTable<T>(props: RuntimeDataTableProps<T>) {
  if (props.rows.length === 0) {
    return <Text c="dimmed">{props.empty}</Text>;
  }
  return (
    <Table.ScrollContainer minWidth={props.minWidth}>
      <Table verticalSpacing="sm" striped highlightOnHover>
        <Table.Thead>
          <Table.Tr>
            {props.columns.map((column) => (
              <Table.Th key={column.header}>{column.header}</Table.Th>
            ))}
          </Table.Tr>
        </Table.Thead>
        <Table.Tbody>
          {props.rows.map((row, index) => (
            <Table.Tr key={props.rowKey(row, index)}>
              {props.columns.map((column) => (
                <Table.Td key={column.header}>{column.render(row, index)}</Table.Td>
              ))}
            </Table.Tr>
          ))}
        </Table.Tbody>
      </Table>
    </Table.ScrollContainer>
  );
}

export function RuntimeGoroutineTable({ groups }: { groups: readonly RuntimeGoroutineGroup[] }) {
  return (
    <RuntimeDataTable
      rows={groups}
      empty="No goroutine rows were reported."
      minWidth={860}
      rowKey={(group, index) => `${group.state}:${group.topFunction}:${String(index)}`}
      columns={[
        {
          header: "Count",
          render: (group) => <Text fw={800}>{numberValue(group.count)}</Text>,
        },
        {
          header: "State",
          render: (group) => (
            <Badge color={group.state.includes("running") ? "teal" : "gray"} variant="light">
              {group.state || "unknown"}
            </Badge>
          ),
        },
        {
          header: "Top function",
          render: (group) => <Code>{group.topFunction || "unknown"}</Code>,
        },
        {
          header: "Sample stack",
          render: (group) => (
            <Code block style={{ maxHeight: 180, overflow: "auto", whiteSpace: "pre-wrap" }}>
              {group.sampleStack || ""}
            </Code>
          ),
        },
      ]}
    />
  );
}

export function RuntimeThreadsTable({ threads }: { threads: readonly RuntimeThread[] }) {
  return (
    <RuntimeDataTable
      rows={threads}
      empty="No OS thread details were reported."
      minWidth={680}
      rowKey={(thread) => String(thread.tid)}
      columns={[
        { header: "TID", render: (thread) => numberValue(thread.tid) },
        { header: "Name", render: (thread) => thread.name || "thread" },
        { header: "State", render: (thread) => <Badge color="gray" variant="light">{thread.state || "?"}</Badge> },
        { header: "CPU", render: (thread) => `${numberValue(thread.cpuSeconds).toFixed(2)}s` },
        { header: "Wait", render: (thread) => <Code>{thread.waitChannel || "-"}</Code> },
      ]}
    />
  );
}

export function RuntimeChildrenTable({ children }: { children: readonly RuntimeChildProcess[] }) {
  return (
    <RuntimeDataTable
      rows={children}
      empty="No child processes."
      minWidth={720}
      rowKey={(child) => String(child.pid)}
      columns={[
        { header: "PID", render: (child) => numberValue(child.pid) },
        { header: "Name", render: (child) => child.name || "process" },
        { header: "State", render: (child) => <Badge color="gray" variant="light">{child.state || "?"}</Badge> },
        { header: "CPU", render: (child) => `${numberValue(child.cpuSeconds).toFixed(2)}s` },
        { header: "Command", render: (child) => <Code>{child.command || child.name || "-"}</Code> },
      ]}
    />
  );
}
