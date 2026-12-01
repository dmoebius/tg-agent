# Keep the user's data on a Data Disk; replace the System Disk instead of upgrading it

The VM gets two disks: the System Disk (Ubuntu LTS and the tooling Provisioning installs) and the Data Disk, mounted on `/home`, which holds the Workspace, logins, Takopi's config and the Sessions. A new Ubuntu release is meant to arrive as a fresh System Disk built from the new cloud image and provisioned from scratch, with the Data Disk re-attached, rather than as an in-place `do-release-upgrade`, whose extra steps differ from release to release and cannot run unattended. Updates stay within the installed release (`apt full-upgrade`).

## Considered Options

- **In-place release upgrade** (one disk): needs release-specific manual steps and has no way back if it fails halfway.
- **Rolling-release distribution**: trades one planned step every few years for possible breakage on every unattended Update, and would mean rewriting Provisioning, which relies on Debian/Ubuntu packages and vendor apt repositories.

## Consequences

- Everything Sessions install outside `/home` (e.g. with `sudo apt`) lives on the System Disk and is lost when it is replaced.
- The agent user must keep the same UID on every System Disk (cloud-init's first user, 1000), since the files on the Data Disk carry it.
- VMs from before this decision are migrated by an Update: it attaches a Data Disk, and `/home` is copied onto it during the next boot, before any service uses it. The old `/home` is kept on the System Disk until the user deletes it.
- Replacing the System Disk (a "rebuild" command) is not implemented yet. Provisioning already copes with a Data Disk that holds homes, but the first Provisioning of a new System Disk still writes a fresh `takopi.toml` and would have to merge the existing one instead.
