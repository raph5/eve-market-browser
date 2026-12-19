# EVE online market browser

An in-game market clone  
Available at http://evemarketbrowser.com/


## Install

**Dependencies:**  
Go 1.24, Bun and Zig on the build machine

**Build:**  
Run `./bundle.sh`. It writes `build/emb.tar.gz`, an archive with everything
needed to run the application on a Debian 12 x86-64 server.

**Install:**  
Follow [INSTALL.md](INSTALL.md), which is also in the archive.

**Update:**  
Run `./update.sh user@host`. It builds the application, syncs it with `/opt/emb`
on the server and restarts the service.
