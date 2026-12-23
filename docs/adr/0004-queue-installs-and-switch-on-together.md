# Queue installs and switch them on together

brosa queues the extensions a user ticks, starts the browser through Chromium's debugging interface, and switches them all on from the browser's own extensions page. Chromium normally asks about each queued extension and gives no way to turn that off, to stop other software adding extensions unnoticed. Confirming around 30 extensions one by one would defeat brosa's purpose, so its own checklist is the approval instead, and it must never switch on anything that isn't ticked.

## Considered Options

- **Web Store pages:** a click or more per extension. Kept only as a last resort.
- **Loading extension files directly:** needs no prompt, but the extensions are gone after a restart.
- **macOS policy profile:** one approval in System Settings, but it covers every profile in the browser. Not tested; it may still suit Google Chrome.
- **Editing the browser's signed extension list:** means forging the browser's tamper protection.

## Consequences

- The install files have to stay in place, because Chromium removes the extensions if they're deleted.
- A browser's other profiles get the queued extensions too, switched off.
- A queued install takes over a normal install of the same extension in other profiles, so removing its file would uninstall it there too. `undo` keeps the file, and only switches the extension off, if another profile had it first or has it switched on.
- Google's own Chrome builds block the debugging interface on the normal data folder, so Chrome needs another method.
