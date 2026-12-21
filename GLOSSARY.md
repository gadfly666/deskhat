# deskhat

deskhat gives each workspace folder its own account on a git hosting service, so git and the service's CLI act as that account anywhere inside the folder. The name is a metaphor: you wear a different hat at each desk.

## Language

**Workspace**:
A folder whose repos all act as one chosen account per service. Workspaces don't nest.
_Avoid_: Desk (only in the tagline explaining the name), project, folder

**Account**:
One login on one service host, identified by service, host and username. Several workspaces can share one account.
_Avoid_: Hat (only in the tagline), user, profile, identity, login

**Service**:
A git hosting product that deskhat supports, such as GitLab or GitHub.
_Avoid_: Provider, forge, platform

**Host**:
One running instance of a service, such as gitlab.com or a company's own GitLab.
_Avoid_: Instance, server, domain

**Adapter**:
deskhat's description of everything specific to one service.
_Avoid_: Plugin, driver, backend

**Shim**:
The small launcher placed before a service's CLI on PATH, so the CLI acts as the workspace's account.
_Avoid_: Wrapper, proxy

**Token store**:
Where deskhat keeps each account's secrets.
_Avoid_: Keychain, vault, credential store
