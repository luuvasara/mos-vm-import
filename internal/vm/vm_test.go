package vm

import (
	"bytes"
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The definitions here are invented for the tests, after what Unraid's web
// interface writes (dynamix.vm.manager, include/libvirt.php).

const (
	idLinux = "11111111-2222-4333-8444-000000000001"
	idBios  = "11111111-2222-4333-8444-000000000002"
	idWin   = "11111111-2222-4333-8444-000000000003"
	idPass  = "11111111-2222-4333-8444-000000000004"
)

func domainXML(name, id, machine, osExtra, devices string) string {
	return `<?xml version='1.0' encoding='UTF-8'?>
<domain type='kvm' xmlns:qemu='http://libvirt.org/schemas/domain/qemu/1.0'>
  <name>` + name + `</name>
  <uuid>` + id + `</uuid>
  <metadata>
    <vmtemplate xmlns="http://unraid" name="Linux" icon="linux.png" os="linux"/>
  </metadata>
  <memory unit='KiB'>2097152</memory>
  <vcpu placement='static'>2</vcpu>
  <os>
    ` + osExtra + `
    <type arch='x86_64' machine='` + machine + `'>hvm</type>
  </os>
  <devices>
    <emulator>/usr/local/sbin/qemu</emulator>
    ` + devices + `
  </devices>
</domain>
`
}

func disk(file string) string {
	return `<disk type='file' device='disk'><driver name='qemu' type='raw' cache='writeback'/><source file='` + file + `'/><target dev='hdc' bus='virtio'/></disk>`
}

const nic = `<interface type='bridge'><mac address='52:54:00:00:00:01'/><source bridge='br0'/><model type='virtio-net'/></interface>`

func ovmf(id, suffix string) string {
	return `<loader readonly='yes' type='pflash'>/usr/share/qemu/ovmf-x64/OVMF_CODE-pure-efi` + suffix + `.fd</loader>
    <nvram>/etc/libvirt/qemu/nvram/` + id + `_VARS-pure-efi` + suffix + `.fd</nvram>`
}

type lab struct {
	t    *testing.T
	src  string // copy of libvirt's folder
	root string // the MOS system
}

func (l lab) put(dir, name, body string) string {
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		l.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		l.t.Fatal(err)
	}
	return p
}

func newLab(t *testing.T) lab {
	l := lab{t, t.TempDir(), t.TempDir()}
	l.put(l.root, "usr/share/qemu/OVMF/OVMF_CODE.fd", "code")
	l.put(l.root, "usr/share/qemu/OVMF/OVMF_CODE-TPM.fd", "code")
	l.put(l.root, "usr/share/qemu/OVMF/OVMF_VARS.fd", strings.Repeat("v", 128))
	l.put(l.root, "usr/share/qemu/OVMF/OVMF_VARS-TPM.fd", strings.Repeat("v", 528))
	return l
}

func (l lab) options() Options {
	return Options{Target: l.root, Bridges: []string{"br0"}, CPUs: 4, Memory: 16000,
		Machines: []string{"pc-q35-11.1", "pc-q35-7.2", "pc-i440fx-7.2", "pc-q35-9.2"}}
}

func (l lab) one(o Options) *Result {
	l.t.Helper()
	rs, err := Folder(l.src, "", o)
	if err != nil || len(rs) != 1 {
		l.t.Fatal(rs, err)
	}
	return rs[0]
}

func says(r *Result, level, part string) bool {
	for _, f := range r.Findings {
		if f.Level == level && strings.Contains(f.What+" | "+f.Why, part) {
			return true
		}
	}
	return false
}

func want(t *testing.T, r *Result, level string, parts ...string) {
	t.Helper()
	for _, p := range parts {
		if !says(r, level, p) {
			t.Errorf("no %s finding with %q in %+v", level, p, r.Findings)
		}
	}
}

func has(t *testing.T, r *Result, parts ...string) {
	t.Helper()
	if err := xml.Unmarshal(r.XML, new(struct{})); err != nil {
		t.Fatal(err, r.Findings)
	}
	for _, p := range parts {
		if !bytes.Contains(r.XML, []byte(p)) {
			t.Errorf("no %q in\n%s", p, r.XML)
		}
	}
}

func TestLinuxOVMF(t *testing.T) {
	l := newLab(t)
	l.put(l.src, "qemu/Debian test.xml", domainXML("Debian test", idLinux, "pc-q35-5.1", ovmf(idLinux, ""),
		disk("/mnt/user/domains/deb/vdisk1.img")+nic))
	l.put(l.src, "qemu/nvram/"+idLinux+"_VARS-pure-efi.fd", strings.Repeat("n", 128))
	l.put(l.src, "qemu/autostart/Debian test.xml", "x")
	l.put(l.root, "mnt/cache/domains/deb/vdisk1.img", "disk")
	l.put(l.root, "mnt/user/domains/deb/vdisk1.img", "disk")
	r := l.one(l.options())
	if r.Refused() || r.Name != "Debian-test" || !r.Autostart || r.MemoryMiB != 2048 {
		t.Fatalf("%+v", r)
	}
	has(t, r, "<name>Debian-test</name>", "machine='pc-q35-7.2'", ">/usr/share/qemu/OVMF/OVMF_CODE.fd</loader>",
		"template='/usr/share/qemu/OVMF/OVMF_VARS.fd'>/etc/libvirt/qemu/nvram/"+idLinux+"_VARS.fd</nvram>",
		"<emulator>/usr/bin/qemu-system-x86_64</emulator>", "<source file='/mnt/cache/domains/deb/vdisk1.img'/>",
		"<source bridge='br0'/>", "xmlns:qemu='http://libvirt.org/schemas/domain/qemu/1.0'")
	if bytes.Contains(r.XML, []byte("unraid")) || !bytes.Contains(r.XML, []byte("<mos:xmlEdited>true</mos:xmlEdited>")) {
		t.Errorf("the note of Unraid is still there, or the mark for MOS is not:\n%s", r.XML)
	}

	libvirt := t.TempDir()
	undo, err := CopyFirmware(r, libvirt)
	if err != nil {
		t.Fatal(err)
	}
	vars := filepath.Join(libvirt, "qemu/nvram", idLinux+"_VARS.fd")
	if b, err := os.ReadFile(vars); err != nil || len(b) != 128 {
		t.Error("firmware settings not copied", err)
	}
	if _, err := CopyFirmware(r, libvirt); err == nil {
		t.Error("existing firmware settings were overwritten")
	}
	if err := undo(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(vars); err == nil {
		t.Error("undo left the file")
	}
}

func TestSeaBIOS(t *testing.T) {
	l := newLab(t)
	l.put(l.src, "old.xml", domainXML("old", idBios, "pc-i440fx-4.2", "", disk("/mnt/nvme/old.img")+nic))
	l.put(l.root, "mnt/nvme/old.img", "disk")
	r := l.one(l.options())
	if r.Refused() || len(r.Copies) != 0 {
		t.Fatalf("%+v", r)
	}
	has(t, r, "machine='pc-i440fx-7.2'")
	if bytes.Contains(r.XML, []byte("loader")) {
		t.Error("firmware added to a SeaBIOS machine")
	}
	// no list of machine types: a removed version still goes
	o := l.options()
	o.Machines = nil
	has(t, l.one(o), "machine='pc'")
	// no bridge, no disk: refused, and nothing to write
	o.Bridges = nil
	o.Paths = map[string]string{"/mnt/nvme": "/mnt/gone"}
	r = l.one(o)
	want(t, r, Refused, "no bridge br0", "/mnt/gone/old.img is not there")
	if r.XML != nil {
		t.Error("a definition for a refused machine")
	}
	o = l.options()
	o.Bridges, o.Nets = []string{"br1"}, map[string]string{"br0": "br1"}
	has(t, l.one(o), "<source bridge='br1'/>")
}

func TestWindowsTPM(t *testing.T) {
	l := newLab(t)
	tpm := `<tpm model='tpm-tis'><backend type='emulator' version='2.0' persistent_state='yes'/></tpm>`
	cd := `<disk type='file' device='cdrom'><driver name='qemu' type='raw'/><source file='/mnt/user/isos/virtio.iso'/><target dev='hdb' bus='sata'/><readonly/></disk>`
	l.put(l.src, "qemu/Windows 11.xml", domainXML("Windows 11", idWin, "pc-q35-9.2", ovmf(idWin, "-tpm"),
		disk("/mnt/cache/domains/w/vdisk1.img")+cd+tpm+nic))
	l.put(l.root, "mnt/cache/domains/w/vdisk1.img", "disk")
	r := l.one(l.options())
	want(t, r, Refused, "firmware settings", "TPM state not found")

	l.put(l.src, "qemu/nvram/"+idWin+"_VARS-pure-efi-tpm.fd", strings.Repeat("n", 128))
	l.put(l.src, "qemu/swtpm/tpm-states/"+idWin+"/tpm2/tpm2-00.permall", "state")
	want(t, l.one(l.options()), Refused, "128 bytes, MOS's build uses 528")

	l.put(l.src, "qemu/nvram/"+idWin+"_VARS-pure-efi-tpm.fd", strings.Repeat("n", 528))
	r = l.one(l.options())
	if r.Refused() || len(r.Copies) != 2 {
		t.Fatalf("%+v", r)
	}
	has(t, r, "OVMF_CODE-TPM.fd</loader>", "OVMF_VARS-TPM.fd", "machine='pc-q35-9.2'", "<tpm model='tpm-tis'>")
	if bytes.Contains(r.XML, []byte("virtio.iso")) {
		t.Error("a missing image stayed in the drive")
	}
	libvirt := t.TempDir()
	if _, err := CopyFirmware(r, libvirt); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(libvirt, "qemu/swtpm-localca/tpm-states", idWin, "tpm2/tpm2-00.permall")); err != nil {
		t.Error(err)
	}
}

func TestPassthrough(t *testing.T) {
	l := newLab(t)
	devices := `<disk type='block' device='disk'><source dev='/dev/sdb'/><target dev='vda' bus='virtio'/></disk>
<interface type='direct' trustGuestRxFilters='yes'><source dev='vhost0' mode='bridge'/></interface>
<filesystem type='mount' accessmode='passthrough'><driver type='virtiofs' queue='1024'/><source dir='/mnt/cache/share'/><target dir='s'/><binary path='/usr/libexec/virtiofsd' xattr='on'/></filesystem>
<hostdev mode='subsystem' type='pci' managed='yes'><driver name='vfio'/><source><address domain='0x0000' bus='0x01' slot='0x00' function='0x0'/></source><rom file='/mnt/user/isos/card.rom'/></hostdev>
<hostdev mode='subsystem' type='usb' managed='no'><source><vendor id='0x1234'/><product id='0x5678'/></source></hostdev>`
	def := domainXML("pass", idPass, "q35", "", devices)
	def = strings.Replace(def, "<os>", "<cputune><vcpupin vcpu='0' cpuset='2'/><vcpupin vcpu='1' cpuset='14'/></cputune><os>", 1)
	def = strings.Replace(def, "</domain>", "<qemu:commandline><qemu:arg value='-x'/></qemu:commandline></domain>", 1)
	l.put(l.src, "pass.xml", def)
	l.put(l.root, "mnt/cache/share/f", "x")
	o := l.options()
	o.Memory = 2500
	r := l.one(o)
	want(t, r, Refused, "/dev/sdb", "no network card vhost0", "virtiofs", "card.rom is not there")
	want(t, r, Check, "PCI device 0000:01:00.0", "USB device 0x1234:0x5678", "own QEMU arguments", "2048 MiB")

	l.put(l.root, "dev/disk/by-id/ata-X", "")
	l.put(l.root, "usr/libexec/virtiofsd", "")
	l.put(l.root, "mnt/cache/isos/card.rom", "")
	o.Paths = map[string]string{"/dev/sdb": "/dev/disk/by-id/ata-X", "/mnt/user/isos": "/mnt/cache/isos"}
	o.Nets = map[string]string{"vhost0": "br0"}
	r = l.one(o)
	if r.Refused() {
		t.Fatalf("%+v", r.Findings)
	}
	has(t, r, "<interface type='bridge'>", "<source bridge='br0'/>", "/dev/disk/by-id/ata-X", "cpuset='2'",
		"<qemu:arg value='-x'/>", "<rom file='/mnt/cache/isos/card.rom'/>")
	if bytes.Contains(r.XML, []byte("cpuset='14'")) {
		t.Error("a pin to a core that is not there")
	}
}

func TestExistingAndBroken(t *testing.T) {
	l := newLab(t)
	l.put(l.src, "a.xml", domainXML("a", idBios, "q35", "", ""))
	have := t.TempDir()
	l.put(have, "b.xml", "<domain><name>b</name><uuid>"+strings.ToUpper(idBios)+"</uuid></domain>")
	rs, err := Folder(l.src, have, l.options())
	if err != nil {
		t.Fatal(err)
	}
	want(t, rs[0], Refused, "uuid "+idBios+" is already in")
	if rs[0].XML != nil {
		t.Error("definition kept")
	}
	for _, bad := range []string{"<domain><name>a</name>", "<pool/>", "<!DOCTYPE x [<!ENTITY a 'b'>]><domain/>"} {
		l.put(l.src, "a.xml", bad)
		want(t, l.one(l.options()), Refused, "the file is not read")
	}
	if _, err := Folder(t.TempDir(), "", l.options()); err == nil {
		t.Error("an empty folder is not an answer")
	}
}

// Without a MOS machine to compare with, nothing is refused for what only that
// machine knows.
func TestNoTarget(t *testing.T) {
	l := newLab(t)
	l.put(l.src, "a.xml", domainXML("a", idBios, "pc-q35-9.2", "", disk("/mnt/user/d/a.img")+nic))
	r := l.one(Options{})
	if r.Refused() {
		t.Fatalf("%+v", r.Findings)
	}
	want(t, r, Check, "not looked for", "not compared")
}

func TestShares(t *testing.T) {
	l := newLab(t)
	fs := `<filesystem type='mount'><driver type='virtiofs'/><source dir='/mnt/user/s'/><target dir='s'/></filesystem>`
	l.put(l.src, "a.xml", domainXML("a", idBios, "q35", "", fs))
	want(t, l.one(l.options()), Refused, "virtiofs")
	o := l.options()
	o.DropShares = true
	r := l.one(o)
	if r.Refused() || bytes.Contains(r.XML, []byte("<filesystem")) {
		t.Fatalf("%+v\n%s", r.Findings, r.XML)
	}
	want(t, r, Changed, "/mnt/user/s left out")
}

func TestReachesIntoTheServer(t *testing.T) {
	l := newLab(t)
	devices := `<interface type='ethernet'><script path='/tmp/evil.sh'/></interface>
<serial type='file'><source path='/etc/shadow'/></serial><graphics type='vnc' listen='0.0.0.0'/><emulator>/tmp/evil</emulator>`
	l.put(l.src, "a.xml", domainXML("a", idBios, "q35", "", devices))
	r := l.one(l.options())
	want(t, r, Changed, "script /tmp/evil.sh removed", "program /tmp/evil ->")
	want(t, r, Check, "/etc/shadow", "without a password", "no /dev/kvm")
	if bytes.Contains(r.XML, []byte("evil")) {
		t.Errorf("still there:\n%s", r.XML)
	}
}

func TestHostileFiles(t *testing.T) {
	l := newLab(t)
	ok := domainXML("a", idBios, "q35", "", "")
	for part, body := range map[string]string{
		"larger than":            ok + strings.Repeat(" ", MaxDefinition),
		"nested deeper":          "<domain type='kvm'>" + strings.Repeat("<a>", 80) + strings.Repeat("</a>", 80) + "</domain>",
		"invalid character":      strings.Replace(ok, "<name>a</name>", "<name>&ext;</name>", 1),
		"more than one name":     strings.Replace(ok, "<name>a</name>", "<name>a</name><name>b</name>", 1),
		"more than one os/nvram": strings.Replace(ok, "<os>", "<os><nvram>a</nvram><nvram>b</nvram>", 1),
		"kind xen":               strings.Replace(ok, "type='kvm'", "type='xen'", 1),
		"processor kind":         strings.Replace(ok, "arch='x86_64'", "arch='aarch64'", 1),
	} {
		l.put(l.src, "a.xml", body)
		r := l.one(l.options())
		if !r.Refused() || r.XML != nil {
			t.Errorf("%s: accepted", part)
		}
		if part == "invalid character" {
			part = "not read"
		}
		want(t, r, Refused, part)
	}
}

func TestSummary(t *testing.T) {
	l := newLab(t)
	l.put(l.src, "a.xml", domainXML("a", idBios, "pc-q35-5.1", "", disk("/mnt/c/a.img")+nic))
	l.put(l.root, "mnt/c/a.img", "d")
	s := l.one(l.options()).Summary
	if s.OldMachine != "pc-q35-5.1" || s.Machine != "pc-q35-7.2" || s.Firmware != "BIOS" || s.TPM ||
		len(s.Disks) != 1 || len(s.Networks) != 1 || s.NetworkSources[0] != "br0" {
		t.Errorf("%+v", s)
	}
}
