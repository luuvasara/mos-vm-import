<img src="images/vm-import.png" alt="VM Import icon" width="96" align="right">

# mos-vm-import

A plugin for [MOS](https://docs.mos-official.net/), the Modular Operating System for servers and homelabs. It helps you migrate a NAS (network-attached storage) from Unraid: it imports your virtual machines (VMs), that is their libvirt definitions for QEMU/KVM, from a copy of `libvirt.img` into MOS's form, including UEFI (OVMF) firmware settings and TPM state, ex. of a Windows 11 machine. Disk images are used where they are.

## Why this plugin

On Unraid the settings of your virtual machines are in one image file, `libvirt.img`. MOS 0.6.4 has no import for it, so the disk images can move over, but each machine has to be set up again by hand. Without its UEFI settings and TPM state, a Windows 11 machine may ask for its recovery key or not start at all.

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/screenshot-1-dark.png">
  <img src="images/screenshot-1.png" alt="One Unraid virtual machine that cannot be imported yet: machine type, firmware, TPM, memory, disks, network, passthrough and shared folders">
</picture>

*Every machine is shown with what was found, before it is imported.*

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="images/screenshot-2-dark.png">
  <img src="images/screenshot-2.png" alt="For one machine: what stops the import, what to check by hand and what is changed, each with its reason">
</picture>

*What you have to solve by hand is listed before anything is changed.*

## Install

Open Settings, System Configuration, MOS Hub Settings and add [mos-templates](https://github.com/luuvasara/mos-templates), the list of our plugins and app templates: `https://github.com/luuvasara/mos-templates`. Then install "VM Import" from the hub. MOS is not touched until you press Import.

To build the package yourself: `./build.sh` (needs git and Docker) writes `dist/vm-import-*.deb`. `./test.sh` runs the tests.

## Use

1. In MOS, enable virtual machines (Settings, VM) with a folder on a pool.
2. On Unraid, switch the VM service off and copy `libvirt.img` (usually `/mnt/user/system/libvirt/libvirt.img`) to the MOS server, ex. to `/mnt/POOL/appdata/unraid/libvirt.img`. A copy of the folder inside it works too.
3. Open the plugin page, give the path and press "Look". Nothing is changed. Each machine is listed with its machine type, firmware, TPM, disks, network, passthrough and shared folders, what will be changed and why, and what you have to solve by hand.
4. Set networks or changed folders if the page asks for it, and look again.
5. Tick the machines and press "Import". Then check them in MOS and start them yourself.

## What it changes in a definition

- The QEMU program and the OVMF firmware paths become those of MOS. Firmware settings and TPM state are copied.
- A machine type that MOS's QEMU no longer has becomes the oldest of the same family. Windows may ask to be activated again.
- A name with spaces or other signs MOS cannot use is rewritten, ex. `Windows 11` to `Windows-11`. The uuid stays.
- Disks on `/mnt/user/...` point to the pool or disk that holds the file.
- Missing installation or driver CDs are taken out of the drive.
- Unraid's own note in the definition is removed, and the machine is marked as edited by hand: saving it in MOS's form would drop what the form does not know. Edit it as XML.
- Programs that a network card would run on the server (`<script>`) are removed.

## What it never does

- It never replaces or changes a machine or a file that exists.
- It never starts a machine or switches autostart on.
- It never opens, copies or changes a disk image.
- The source is only read. Links in it are not followed; a `libvirt.img` is mounted read-only.

## Limits

- MOS has no virtiofsd, so virtiofs shared folders do not work. Such a machine is refused unless you choose to leave the folder out.
- Passthrough of PCI and USB devices is listed, not set up: addresses and IOMMU (the processor feature that isolates devices) depend on the hardware.
- x86 machines only. At most 100 definitions, each at most 1 MiB.
- A definition runs with root rights (its own QEMU arguments are shown on the page). Import only your own.
- Shut your machines down before you shut the server down.
- Using the page needs an admin account.

## Uninstall

Removing the plugin leaves the imported machines in place. Remove them on MOS's VM page.

## Tested

Tests with made-up definitions, without a MOS server. On 2026-12-31 the import was tried on a real MOS server with one Debian machine: it started, got its address and answered on SSH. Nothing more than that has been tried on MOS.

GPL-2.0, see `LICENSE`.
