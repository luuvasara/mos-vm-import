// Package vm turns the libvirt definition of an Unraid virtual machine into one
// that MOS can run. It reads and writes definitions and small firmware state
// files; it never opens a disk image and never starts anything.
package vm

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Levels of a finding.
const (
	Changed = "changed" // the new definition differs here
	Check   = "check"   // left as it is, a person has to look
	Refused = "refused" // no definition is written for this machine
)

// Where MOS keeps things (mos-api, src/services/vm.service.js).
const (
	emulator  = "/usr/bin/qemu-system-x86_64"
	firmware  = "/usr/share/qemu/OVMF/"
	nvramDir  = "/etc/libvirt/qemu/nvram/"
	virtiofsd = "/usr/libexec/virtiofsd"
)

// Finding is one thing that is changed, to be looked at, or in the way.
type Finding struct {
	Level string `json:"level"`
	What  string `json:"what"`
	Why   string `json:"why"`
}

// Copy is firmware state that the machine needs beside its definition.
type Copy struct {
	From string `json:"from"`
	To   string `json:"to"` // below the libvirt folder, /etc/libvirt on MOS
	Dir  bool   `json:"dir,omitempty"`
}

// Result is what becomes of one definition.
type Result struct {
	File      string    `json:"file"`
	Name      string    `json:"name"`
	OldName   string    `json:"old_name,omitempty"`
	UUID      string    `json:"uuid"`
	MemoryMiB uint64    `json:"memory_mib"`
	Autostart bool      `json:"autostart"`
	Exists    bool      `json:"exists"` // this server already has it
	Summary   Summary   `json:"summary"`
	Findings  []Finding `json:"findings"`
	Copies    []Copy    `json:"copies,omitempty"`
	XML       []byte    `json:"-"` // may hold the password of the screen; nil when refused
}

// Refused says whether something is in the way.
func (r *Result) Refused() bool {
	return slices.ContainsFunc(r.Findings, func(f Finding) bool { return f.Level == Refused })
}

func (r *Result) add(level, what, why string) {
	r.Findings = append(r.Findings, Finding{level, what, why})
}

// Options say what is known about the MOS machine. Without Target nothing is
// compared with a machine and more is left to be checked.
type Options struct {
	Target   string            // root folder of the MOS system, "/" on MOS itself
	Bridges  []string          // bridges of that machine
	Machines []string          // machine types of its QEMU
	CPUs     int               // 0: unknown
	Memory   uint64            // MiB, 0: unknown
	Nets     map[string]string // network name in the definition -> name on MOS
	Paths    map[string]string // path prefix -> path prefix
	// DropShares leaves out shared folders that this MOS cannot serve.
	DropShares bool
}

var (
	uuidForm = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)
	// The names MOS takes for a new machine. It also puts them unquoted into
	// virsh commands, so a space in a name would break start and stop.
	nameForm  = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	nameOther = regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
	versioned = regexp.MustCompile(`^pc-(i440fx|q35)-(\d+)\.(\d+)$`)
)

type converter struct {
	r    *Result
	o    Options
	base string // folder the definitions came from
	d    *node
}

// Convert reads one definition. base is the folder with the definitions, which
// may also hold nvram, swtpm and autostart as libvirt keeps them.
func Convert(file, base string, o Options) *Result {
	r := &Result{File: file, Name: strings.TrimSuffix(filepath.Base(file), ".xml"), Findings: []Finding{}}
	b, err := os.ReadFile(file)
	var d *node
	if err == nil {
		d, err = parse(b)
	}
	if err == nil && d.name.Local != "domain" {
		err = fmt.Errorf("the outer element is %q, not domain", d.name.Local)
	}
	if err != nil {
		r.add(Refused, "the file is not read", err.Error())
		return r
	}
	c := &converter{r: r, o: o, base: base, d: d}
	if !c.shape() {
		return r
	}
	oldMachine := d.get("os", "type").val("machine")
	c.identity()
	c.metadata()
	c.machine()
	c.firmware()
	c.tpm()
	c.resources()
	c.disks()
	c.networks()
	c.folders()
	c.devices()
	c.host()
	for _, e := range d.all("devices", "emulator") {
		if e.text() != emulator {
			c.r.add(Changed, "program "+e.text()+" -> "+emulator, "MOS has its own QEMU there; Unraid's is a wrapper script around it")
			e.setText(emulator)
		}
	}
	r.Summary = summarize(d, oldMachine)
	if !r.Refused() {
		markEdited(d)
		var w strings.Builder
		d.write(&w)
		w.WriteString("\n")
		r.XML = []byte(w.String())
	}
	return r
}

func (c *converter) identity() {
	name := c.d.get("name")
	if name.text() == "" {
		c.r.add(Refused, "no name", "libvirt knows a machine by its name")
		return
	}
	c.r.Name = name.text()
	if _, err := os.Lstat(filepath.Join(c.base, "autostart", filepath.Base(c.r.File))); err == nil {
		c.r.Autostart = true
		c.r.add(Check, "it started by itself on Unraid", "autostart is not turned on here; turn it on in MOS after one good start")
	}
	if !nameForm.MatchString(c.r.Name) {
		c.r.OldName = c.r.Name
		c.r.Name = strings.Trim(nameOther.ReplaceAllString(c.r.Name, "-"), "-")
		if c.r.Name == "" {
			c.r.add(Refused, "name "+c.r.OldName, "nothing is left of it in the letters, digits, _ and - that MOS takes")
			return
		}
		name.setText(c.r.Name)
		c.r.add(Changed, fmt.Sprintf("name %q -> %q", c.r.OldName, c.r.Name), "MOS takes letters, digits, _ and - only and cannot start a machine with a space in its name")
	}
	c.r.UUID = c.d.get("uuid").text()
	if !uuidForm.MatchString(c.r.UUID) {
		c.r.add(Refused, "no usable uuid", "firmware settings and TPM state are filed under it; a new one would lose them")
	}
}

// metadata takes Unraid's own block out; other blocks stay.
func (c *converter) metadata() {
	m := c.d.get("metadata")
	if m == nil {
		return
	}
	for _, k := range slices.Clone(m.kids) {
		n, ok := k.(*node)
		if !ok {
			continue
		}
		if n.name.Local == "vmtemplate" && strings.Contains(n.val("xmlns"), "unraid") {
			m.remove(n)
			what := "Unraid's vmtemplate note removed"
			if s := n.val("os"); s != "" {
				what += " (system " + s + ")"
			}
			c.r.add(Changed, what, "only Unraid's pages read it; the icon can be chosen again in MOS")
		}
	}
	if m.empty() {
		c.d.remove(m)
	}
}

func (c *converter) machine() {
	t := c.d.get("os", "type")
	old := t.val("machine")
	m := versioned.FindStringSubmatch(old)
	if m == nil {
		return // q35, pc or nothing: libvirt takes the newest
	}
	if len(c.o.Machines) == 0 {
		major, _ := strconv.Atoi(m[2])
		minor, _ := strconv.Atoi(m[3])
		if major > 6 || major == 6 && minor > 0 {
			c.r.add(Check, "machine type "+old, "not compared with the QEMU of this server, which did not list its machine types")
			return
		}
		alias := map[string]string{"i440fx": "pc", "q35": "q35"}[m[1]]
		t.set("machine", alias)
		c.r.add(Changed, "machine type "+old+" -> "+alias, "QEMU has removed versions up to 6.0; this is new hardware to the guest, Windows may ask to be activated again")
		return
	}
	if slices.Contains(c.o.Machines, old) {
		return
	}
	family, best, low := "pc-"+m[1]+"-", "", 0
	for _, x := range c.o.Machines {
		if v := versioned.FindStringSubmatch(x); v != nil && strings.HasPrefix(x, family) {
			a, _ := strconv.Atoi(v[2])
			b, _ := strconv.Atoi(v[3])
			if best == "" || a*1000+b < low {
				best, low = x, a*1000+b
			}
		}
	}
	if best == "" {
		c.r.add(Refused, "machine type "+old, "the QEMU of MOS has no "+m[1]+" machine")
		return
	}
	t.set("machine", best)
	c.r.add(Changed, "machine type "+old+" -> "+best, "the QEMU of MOS does not have the old one; this is its oldest of the same kind, Windows may ask to be activated again")
}

// size of a file, -1 if there is none
func size(p string) int64 {
	s, err := os.Stat(p)
	if err != nil || !s.Mode().IsRegular() {
		return -1
	}
	return s.Size()
}

func (c *converter) on(p string) string { return filepath.Join(c.o.Target, p) }

func (c *converter) firmware() {
	osn := c.d.get("os")
	loader := osn.get("loader")
	auto := osn.val("firmware") == "efi"
	if loader == nil && !auto {
		return // SeaBIOS
	}
	old := loader.text()
	secure := loader.val("secure") == "yes" || strings.Contains(strings.ToLower(path.Base(old)), "tpm") ||
		strings.Contains(path.Base(old), "secboot")
	code, vars := firmware+"OVMF_CODE.fd", firmware+"OVMF_VARS.fd"
	if secure {
		code, vars = firmware+"OVMF_CODE-TPM.fd", firmware+"OVMF_VARS-TPM.fd"
	}
	if loader == nil {
		loader = osn.add("loader")
	}
	if auto {
		osn.unset("firmware")
		if f := osn.get("firmware"); f != nil {
			osn.remove(f)
		}
	}
	loader.set("readonly", "yes")
	loader.set("type", "pflash")
	loader.unset("secure") // MOS's builds are made without SMM enforcement
	if old != code {
		loader.setText(code)
		c.r.add(Changed, "firmware "+old+" -> "+code, "where MOS keeps its OVMF builds")
	}
	if c.o.Target != "" && size(c.on(code)) < 0 {
		c.r.add(Refused, "firmware "+code, "this MOS does not have the file")
	}

	nv := osn.get("nvram")
	if nv == nil {
		nv = osn.add("nvram")
	}
	oldVars := nv.text()
	to := nvramDir + c.r.UUID + "_VARS.fd"
	if f := nv.val("format"); f != "" && f != "raw" {
		c.r.add(Refused, "firmware settings in "+f+" form", "convert the copy to raw first: qemu-img convert -O raw")
		return
	}
	nv.set("template", vars)
	nv.unset("templateFormat")
	nv.setText(to)
	from := filepath.Join(c.base, "nvram", path.Base(oldVars))
	switch n := size(from); {
	case oldVars == "" || n < 0:
		c.r.add(Refused, "firmware settings "+oldVars+" not found", "they hold the boot entries, a guest may not start without them; copy libvirt's qemu/nvram folder beside the definitions")
	case c.o.Target != "" && size(c.on(vars)) >= 0 && size(c.on(vars)) != n:
		c.r.add(Refused, fmt.Sprintf("firmware settings are %d bytes, MOS's build uses %d", n, size(c.on(vars))), "they belong to another layout of OVMF (2 MB or 4 MB) and are not read by this one")
	default:
		if c.o.Target == "" {
			c.r.add(Check, "size of the firmware settings not compared", "a 2 MB and a 4 MB OVMF do not read each other's")
		}
		c.r.Copies = append(c.r.Copies, Copy{From: from, To: "qemu/nvram/" + c.r.UUID + "_VARS.fd"})
		c.r.add(Changed, "firmware settings "+oldVars+" -> "+to+" (copy the file)", "the name MOS gives them; another name is replaced by an empty one when the machine is saved in MOS's form")
	}
}

func (c *converter) tpm() {
	if c.d.get("devices", "tpm", "backend").val("type") != "emulator" {
		return
	}
	for _, sub := range []string{"swtpm/tpm-states", "swtpm-localca/tpm-states"} {
		from := filepath.Join(c.base, sub, c.r.UUID)
		if s, err := os.Stat(from); c.r.UUID != "" && err == nil && s.IsDir() {
			c.r.Copies = append(c.r.Copies, Copy{From: from, To: "qemu/swtpm-localca/tpm-states/" + c.r.UUID, Dir: true})
			c.r.add(Changed, "TPM state goes to swtpm-localca/tpm-states (copy the folder)", "MOS's QEMU package keeps it there, Unraid in swtpm/tpm-states")
			return
		}
	}
	c.r.add(Refused, "TPM state not found", "with an empty TPM a BitLocker disk asks for its recovery key; copy libvirt's qemu/swtpm folder beside the definitions")
}

func mib(n *node) uint64 {
	v, _ := strconv.ParseUint(n.text(), 10, 64)
	switch strings.ToLower(n.val("unit")) {
	case "g", "gib":
		return v * 1024
	case "m", "mib":
		return v
	case "b", "bytes":
		return v >> 20
	}
	return v >> 10 // libvirt's unit is KiB
}

// cpuList reads "0-3,7". A form it does not know gives ok false.
func cpuList(s string) (max int, ok bool) {
	for part := range strings.SplitSeq(s, ",") {
		a, b, isRange := strings.Cut(strings.TrimSpace(part), "-")
		if !isRange {
			b = a
		}
		_, e1 := strconv.Atoi(a)
		n, e2 := strconv.Atoi(b)
		if e1 != nil || e2 != nil {
			return 0, false
		}
		if n > max {
			max = n
		}
	}
	return max, true
}

func (c *converter) resources() {
	c.r.MemoryMiB = mib(c.d.get("memory"))
	if c.o.Memory > 0 && c.r.MemoryMiB >= c.o.Memory*3/4 {
		c.r.add(Check, fmt.Sprintf("%d MiB of memory, the machine has %d", c.r.MemoryMiB, c.o.Memory), "there may not be enough left for MOS, its pools and containers")
	}
	tune := c.d.get("cputune")
	if tune == nil {
		return
	}
	dropped := 0
	for _, k := range slices.Clone(tune.kids) {
		p, ok := k.(*node)
		if !ok || p.val("cpuset") == "" {
			continue
		}
		if top, ok := cpuList(p.val("cpuset")); ok && c.o.CPUs > 0 && top >= c.o.CPUs {
			tune.remove(p)
			dropped++
		}
	}
	if dropped > 0 {
		c.r.add(Changed, fmt.Sprintf("%d processor pins removed", dropped), fmt.Sprintf("they name cores this machine does not have (it has %d)", c.o.CPUs))
	}
	if tune.empty() {
		c.d.remove(tune)
	} else {
		c.r.add(Check, "processor pinning kept", "core numbers depend on the processor, and cores Unraid had set aside (isolcpus) are not set aside on MOS")
	}
}

var userShare = regexp.MustCompile(`^/mnt/user\d*/(.+)$`)
var notPool = regexp.MustCompile(`^(user\d*|disks|remotes|addons|rootshare)$`)
var arrayDisk = regexp.MustCompile(`^disk\d+$`)
var arrayPool = regexp.MustCompile(`^array\d*$`)

// places are the pools and disks of the target that hold the file of a user
// share path.
func (c *converter) places(rest string) []string {
	entries, err := os.ReadDir(c.on("/mnt"))
	if err != nil {
		return nil
	}
	var found []string
	for _, e := range entries {
		if !notPool.MatchString(e.Name()) && size(c.on("/mnt/"+e.Name()+"/"+rest)) >= 0 {
			found = append(found, e.Name())
		}
	}
	return found
}

// realPlace picks the one place of a file. /mnt/diskN and the array's pool show
// the same file.
func realPlace(found []string) string {
	if len(found) == 1 {
		return found[0]
	}
	if len(found) == 2 {
		for i, d := range found {
			if arrayDisk.MatchString(d) && arrayPool.MatchString(found[1-i]) {
				return d
			}
		}
	}
	return ""
}

func (c *converter) mapped(p string) string {
	best := ""
	for from := range c.o.Paths {
		f := strings.TrimRight(from, "/")
		if (p == f || strings.HasPrefix(p, f+"/")) && len(from) > len(best) {
			best = from
		}
	}
	if best == "" {
		return p
	}
	return strings.TrimRight(c.o.Paths[best], "/") + strings.TrimPrefix(p, strings.TrimRight(best, "/"))
}

func (c *converter) disks() {
	for _, d := range c.d.all("devices", "disk") {
		src := d.get("source")
		cd := d.val("device") == "cdrom" || d.val("device") == "floppy"
		if dev := src.val("dev"); dev != "" {
			to := c.mapped(dev)
			if to != dev {
				src.set("dev", to)
				c.r.add(Changed, "device "+dev+" -> "+to, "as set under Changed folders")
			}
			switch {
			case !strings.HasPrefix(to, "/dev/disk/by-id/"):
				c.r.add(Refused, "whole device "+to, "such names change between systems and starts; under Changed folders give "+dev+" its /dev/disk/by-id/ name")
			case c.o.Target != "" && !exists(c.on(to)):
				c.r.add(Refused, "whole device "+to+" is not there", "the machine would not start")
			default:
				c.r.add(Check, "whole device "+to+" is given to the machine", "no array, pool or other machine may use it at the same time")
			}
			continue
		}
		file := src.val("file")
		if file == "" {
			continue
		}
		to := c.mapped(file)
		why := "as set under Changed folders"
		if m := userShare.FindStringSubmatch(to); m != nil && c.o.Target != "" {
			found := c.places(m[1])
			if p := realPlace(found); p != "" {
				to, why = "/mnt/"+p+"/"+m[1], "the file is there; this skips the merging layer, as Unraid did at each start. Keep a mover from moving it"
			} else if len(found) > 1 {
				c.r.add(Check, "disk "+to+" is in several places: "+strings.Join(found, ", "), "left on the share path; see which copy is the right one")
			}
		}
		if to != file {
			src.set("file", to)
			c.r.add(Changed, "file "+file+" -> "+to, why)
		}
		switch {
		case c.o.Target == "":
			c.r.add(Check, "file "+to+" not looked for", "nothing to compare with")
		case exists(c.on(to)):
			if userShare.MatchString(to) {
				c.r.add(Check, "disk stays on the share path "+to, "something must serve /mnt/user at each start of the machine; direct I/O (cache='none') may fail through a merging layer")
			}
		case cd:
			d.remove(src)
			c.r.add(Changed, "drive emptied, "+to+" is not there", "a missing installation or driver image stops the start; put one in again in MOS")
		default:
			c.r.add(Refused, "disk "+to+" is not there", "mount its pool, or say under Changed folders where it is, ex. /mnt/user/domains is now /mnt/nvme/domains")
		}
	}
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func (c *converter) networks() {
	for _, i := range c.d.all("devices", "interface") {
		kind := i.val("type")
		attr := map[string]string{"bridge": "bridge", "direct": "dev", "network": "network"}[kind]
		src := i.get("source")
		old := src.val(attr)
		if attr == "" || old == "" {
			c.r.add(Check, "network card of kind "+kind, "not a kind this program knows")
			continue
		}
		name, asked := c.o.Nets[old]
		if !asked {
			name = old
		}
		switch {
		case asked && slices.Contains(c.o.Bridges, name):
			if kind != "bridge" {
				i.set("type", "bridge")
				i.unset("trustGuestRxFilters")
				src.unset("dev")
				src.unset("network")
				src.unset("mode")
				src.set("bridge", name)
			} else {
				src.set("bridge", name)
			}
		case asked:
			src.set(attr, name)
		}
		if asked && name != old {
			c.r.add(Changed, "network "+old+" -> "+name, "as chosen under Networks")
		}
		switch {
		case c.o.Target == "":
			c.r.add(Check, "network "+name+" not compared", "MOS has br0 only when its network card is set to bridged")
		case kind == "network" && i.val("type") == "network":
			c.r.add(Check, "libvirt network "+name, "it must exist and be started: virsh net-list --all")
		case i.val("type") == "bridge" && !slices.Contains(c.o.Bridges, name):
			have := strings.Join(c.o.Bridges, ", ")
			if have == "" {
				have = "none"
			}
			c.r.add(Refused, "no bridge "+name, "bridges here: "+have+". Set the network card to bridged in MOS's network settings, or choose under Networks what "+old+" becomes")
		case i.val("type") == "direct" && !exists(c.on("/sys/class/net/"+name)):
			c.r.add(Refused, "no network card "+name, "choose under Networks a bridge (ex. br0) of MOS for "+old)
		}
	}
}

func (c *converter) folders() {
	for _, f := range c.d.all("devices", "filesystem") {
		dir := f.get("source").val("dir")
		if to := c.mapped(dir); to != dir {
			f.get("source").set("dir", to)
			c.r.add(Changed, "shared folder "+dir+" -> "+to, "as set under Changed folders")
			dir = to
		}
		if f.get("driver").val("type") == "virtiofs" {
			if c.o.DropShares && !exists(c.on(virtiofsd)) {
				for _, dev := range c.d.all("devices") {
					dev.remove(f)
				}
				c.r.add(Changed, "shared folder "+dir+" left out", "MOS has no virtiofsd to serve it; inside the guest, mount the folder over SMB or NFS instead")
				continue
			}
			if b := f.get("binary"); b != nil && b.val("path") != virtiofsd {
				b.set("path", virtiofsd)
				c.r.add(Changed, "virtiofsd at "+virtiofsd, "the usual place of the Debian package")
			}
			if c.o.Target == "" || !exists(c.on(virtiofsd)) {
				level := Check
				if c.o.Target != "" {
					level = Refused
				}
				c.r.add(level, "shared folder "+dir+" uses virtiofs", "MOS 0.6.4 ships no virtiofsd. Switch on 'Leave out shared folders' and mount the folder over SMB or NFS inside the guest")
			}
		} else {
			c.r.add(Check, "shared folder "+dir+" uses 9p", "not tried with the QEMU of MOS")
		}
		if c.o.Target != "" && !exists(c.on(dir)) {
			c.r.add(Refused, "shared folder "+dir+" is not there", "mount its pool, or say under Changed folders where it is")
		}
	}
}

func (c *converter) devices() {
	for _, h := range c.d.all("devices", "hostdev") {
		a := h.get("source", "address")
		switch h.val("type") {
		case "pci":
			num := func(s string) uint64 { n, _ := strconv.ParseUint(s, 0, 32); return n }
			id := fmt.Sprintf("%04x:%02x:%02x.%x", num(a.val("domain")), num(a.val("bus")), num(a.val("slot")), num(a.val("function")))
			c.r.add(Check, "PCI device "+id+" is passed through", "the address must still be the same card (lspci), IOMMU must be on (MOS shows it in the VM settings), and MOS's own driver must be able to let it go")
			if h.get("rom").val("file") != "" {
				f := h.get("rom").val("file")
				if to := c.mapped(f); to != f {
					h.get("rom").set("file", to)
					c.r.add(Changed, "card ROM "+f+" -> "+to, "as set under Changed folders")
					f = to
				}
				if c.o.Target != "" && !exists(c.on(f)) {
					c.r.add(Refused, "card ROM "+f+" is not there", "copy it over, or say under Changed folders where it is")
				}
			}
		case "usb":
			c.r.add(Check, "USB device "+h.get("source", "vendor").val("id")+":"+h.get("source", "product").val("id")+" is passed through", "it must be plugged in; a fixed bus address does not survive the move")
		default:
			c.r.add(Check, "host device of kind "+h.val("type"), "not a kind this program knows")
		}
	}
	for _, i := range c.d.all("devices", "input") {
		if i.val("type") == "evdev" {
			c.r.add(Check, "input device "+i.get("source").val("dev"), "keyboard and mouse names under /dev/input must exist on MOS")
		}
	}
	for _, k := range c.d.kids {
		if n, ok := k.(*node); ok && n.name.Space == "qemu" {
			var w strings.Builder
			n.write(&w)
			c.r.add(Check, "own QEMU arguments ("+full(n.name)+"): "+clip(w.String()), "they go to QEMU as they are, run as root, and may name Unraid's paths or options the newer QEMU dropped; import only a definition you trust")
		}
	}
}
