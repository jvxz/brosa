# Copy extension state whole

Snapshots hold each extension's stored data as unread copies, not a selected set of preferences. Extensions store data however they like, so picking out preferences would need custom code for each one, and a single user can have around 100. The cost is that caches and logins are copied too, so snapshots are larger and must be treated as sensitive.
