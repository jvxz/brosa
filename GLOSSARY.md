# brosa

Saves the browser extensions someone uses, with their data, so they can be brought back in a different browser.

## Language

**Browser family**:
A group of browsers that share the same extension IDs, storage and store, such as Chromium (Arc, Chrome, Helium) or Firefox.
_Avoid_: Engine, vendor

**Profile**:
One browser user's separate set of extensions and data. A browser can hold several, and each **Snapshot** comes from exactly one.
_Avoid_: Browser (when a single profile is meant), account, space

**Snapshot**:
A saved record of one **Profile**'s extensions and their **Extension state** at one moment. It doesn't change when the profile does.
_Avoid_: Backup, export, sync

**Extension state**:
Everything an extension has stored in a **Profile**: preferences, caches and logins alike.
_Avoid_: Settings, config, preferences

**Target**:
The **Profile** a **Snapshot** is being restored into.
_Avoid_: Destination, new browser

**Undo snapshot**:
A **Snapshot** of the **Target** taken just before a restore changes it.
_Avoid_: Backup, rollback

**Queued install**:
An extension the **Target**'s browser has been told to fetch by itself. It stays switched off until the user confirms it.
_Avoid_: Silent install, forced install
