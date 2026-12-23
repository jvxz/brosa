# Put browser families behind one interface

Everything specific to a browser family (finding profiles, reading and writing extension state, installing extensions) sits behind one internal interface from the start, even though Chromium is the only family in v1. Firefox is the expected second family, and it uses different extension IDs, storage and a different store. Waiting until Firefox was needed would have been less work now, with less guessing about the interface, but it risked Chromium details spreading through the code and the snapshot format.
