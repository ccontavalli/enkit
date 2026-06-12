import { Table, Text } from "@mantine/core";
import type { BuildInfoLike } from "./buildinfo_model";
import { formatBuildTimestamp, formatCommit, formatDirtyFiles } from "./buildinfo_model";

export type BuildInfoDetailsProps = {
  build: BuildInfoLike;
};

export function BuildInfoDetails(props: BuildInfoDetailsProps) {
  const build = props.build;
  return (
    <Table striped={false} withTableBorder={false} withColumnBorders={false}>
      <Table.Tbody>
        <Table.Tr>
          <Table.Th>Commit</Table.Th>
          <Table.Td>{build?.gitCommit || "-"}</Table.Td>
        </Table.Tr>
        <Table.Tr>
          <Table.Th>Branch</Table.Th>
          <Table.Td>{build?.gitBranch || "-"}</Table.Td>
        </Table.Tr>
        <Table.Tr>
          <Table.Th>Short commit</Table.Th>
          <Table.Td>{formatCommit(build?.gitCommit)}</Table.Td>
        </Table.Tr>
        <Table.Tr>
          <Table.Th>Builder</Table.Th>
          <Table.Td>{build?.builder || "-"}</Table.Td>
        </Table.Tr>
        <Table.Tr>
          <Table.Th>Built at</Table.Th>
          <Table.Td>{formatBuildTimestamp(build?.buildTimestampUnix)}</Table.Td>
        </Table.Tr>
        <Table.Tr>
          <Table.Th>Workspace</Table.Th>
          <Table.Td>{(build?.dirtyFiles?.length ?? 0) > 0 ? "Dirty" : "Clean"}</Table.Td>
        </Table.Tr>
        <Table.Tr>
          <Table.Th>Dirty files</Table.Th>
          <Table.Td>
            <Text size="sm" style={{ wordBreak: "break-word" }}>{formatDirtyFiles(build?.dirtyFiles)}</Text>
          </Table.Td>
        </Table.Tr>
      </Table.Tbody>
    </Table>
  );
}
