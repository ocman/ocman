# Preview STL files in the browser

Agents that work on 3D models publish STL files. Without a preview, the user has to download each one and open it in another program.

## Decision

Ocman shows STL files from artifacts and conversations in a read-only viewer in the browser, built on Three.js.

- **It loads only after a click.** The viewer, the file and the parser are not requested before that, so other pages do not get slower.
- **A separate worker reads the file,** and closing the preview frees its memory.
- **Size is limited.** Larger files and browsers without the needed graphics support still offer the download.
- **No scale is shown.** An STL file does not contain units.
- **The machine that has the file needs no 3D software.**
- **Public shared pages offer only the download.**

## Considered and left out

- **A plugin.** The plugin system cannot add a preview inside an existing page.
- **A React layer on top of Three.js.** It would not improve how files are read.
- **STEP files, for now.** They need a large extra component whose license must be checked before ocman can distribute it.

## Consequences

The viewer is not a CAD program or a measuring tool. Its code makes ocman and the share relay larger, even for users who never open it. Other formats, such as 3MF, need separate work. The study is in [spec/3d-preview](../../spec/3d-preview/research.md), and usage in [Artifacts](../features/artifacts.md#stl-previews).
