package vm

import (
	"slices"
	"strings"
	"unicode/utf8"
)

// Summary is what a person wants to see of a machine at a glance, taken from
// the new definition.
type Summary struct {
	OldMachine string   `json:"old_machine"`
	Machine    string   `json:"machine"`
	Firmware   string   `json:"firmware"`
	TPM        bool     `json:"tpm"`
	CPUs       string   `json:"cpus"`
	Disks      []string `json:"disks"`
	Networks   []string `json:"networks"`
	// NetworkSources are the names as the definition has them after conversion;
	// the page offers to change them.
	NetworkSources []string `json:"network_sources"`
	Passthrough    []string `json:"passthrough"`
	Shares         []string `json:"shares"`
}

func clip(s string) string {
	const most = 300
	s = strings.Join(strings.Fields(s), " ")
	if len(s) <= most {
		return s
	}
	n := most
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "..."
}

// shape refuses definitions whose parts are there twice: what this program
// reads and changes must be what libvirt reads.
func (c *converter) shape() bool {
	for _, p := range [][]string{{"name"}, {"uuid"}, {"memory"}, {"os"}, {"devices"}, {"os", "type"}, {"os", "loader"}, {"os", "nvram"}} {
		if len(c.d.all(p...)) > 1 {
			c.r.add(Refused, "more than one "+strings.Join(p, "/"), "not a definition libvirt or Unraid writes")
			return false
		}
	}
	if t := c.d.val("type"); t != "kvm" && t != "qemu" {
		c.r.add(Refused, "a machine of kind "+clip(t), "MOS runs kvm and qemu machines")
		return false
	}
	if a := c.d.get("os", "type").val("arch"); a != "" && a != "x86_64" && a != "i686" {
		c.r.add(Refused, "processor kind "+clip(a), "this program converts x86 machines only")
		return false
	}
	return true
}

// host points out, or removes, what reaches into the server itself.
func (c *converter) host() {
	for _, i := range c.d.all("devices", "interface") {
		for _, k := range []string{"script", "downscript"} {
			for _, s := range i.all(k) {
				i.remove(s)
				c.r.add(Changed, "network "+k+" "+clip(s.val("path"))+" removed", "it would run a program on the server as root; Unraid does not write it")
			}
		}
	}
	for _, kind := range []string{"serial", "console", "channel", "parallel"} {
		for _, d := range c.d.all("devices", kind) {
			if t := d.val("type"); t == "file" || t == "pipe" || t == "dev" {
				c.r.add(Check, kind+" port writes to "+clip(d.get("source").val("path"))+" on the server", "libvirt opens it as root; remove it unless you know why it is there")
			}
		}
	}
	for _, d := range c.d.all("devices", "disk") {
		if s := d.get("source"); s != nil && s.val("file") == "" && s.val("dev") == "" {
			c.r.add(Check, "disk of kind "+clip(d.val("type")), "not a file or a device; this program does not check it")
		}
		for _, b := range d.all("backingStore", "source") {
			if f := b.val("file"); f != "" {
				c.r.add(Check, "disk has a backing file "+clip(f), "the machine needs it too, at this path")
			}
		}
	}
	for _, k := range []string{"kernel", "initrd", "acpi"} {
		if n := c.d.get("os", k); n != nil {
			c.r.add(Check, "the machine starts with a "+k+" file of the server", "see that "+clip(n.text()+" "+n.get("table").text())+" is there")
		}
	}
	for _, g := range c.d.all("devices", "graphics") {
		l := g.val("listen")
		if l == "" {
			l = g.get("listen").val("address")
		}
		if (l == "0.0.0.0" || l == "::") && g.val("passwd") == "" {
			c.r.add(Check, "screen ("+g.val("type")+") open to the network without a password", "as on Unraid; set a password in MOS if others use your network")
		}
	}
	if c.o.Target != "" && c.d.val("type") == "kvm" && !exists(c.on("/dev/kvm")) {
		c.r.add(Check, "this server has no /dev/kvm", "switch on virtualisation (Intel VT-x or AMD-V) in the BIOS; without it the machine does not start")
	}
}

// markEdited sets the mark MOS sets when a definition is edited as XML
// (mos-api, _injectXmlEditedMetadata): its form would build the definition
// anew and lose what the form does not know.
func markEdited(d *node) {
	m := d.get("metadata")
	if m == nil {
		m = d.add("metadata")
	}
	for _, k := range slices.Clone(m.kids) {
		if n, ok := k.(*node); ok && n.name.Space == "mos" {
			return
		}
	}
	c := m.add("mos:config")
	c.set("xmlns:mos", "mos:1")
	c.add("mos:xmlEdited").setText("true")
}

func summarize(d *node, oldMachine string) Summary {
	s := Summary{OldMachine: oldMachine, Machine: d.get("os", "type").val("machine"), CPUs: d.get("vcpu").text(),
		Firmware: "BIOS", TPM: d.get("devices", "tpm") != nil,
		Disks: []string{}, Networks: []string{}, NetworkSources: []string{}, Passthrough: []string{}, Shares: []string{}}
	if l := d.get("os", "loader"); l != nil {
		s.Firmware = "UEFI"
		if strings.HasSuffix(l.text(), "-TPM.fd") {
			s.Firmware = "UEFI (TPM build)"
		}
	}
	for _, x := range d.all("devices", "disk") {
		src := x.get("source")
		if p := src.val("file") + src.val("dev"); p != "" {
			if x.val("device") == "cdrom" {
				p += " (CD)"
			}
			s.Disks = append(s.Disks, clip(p))
		}
	}
	for _, x := range d.all("devices", "interface") {
		src := x.get("source")
		name := src.val("bridge") + src.val("dev") + src.val("network")
		s.Networks = append(s.Networks, clip(x.val("type")+" "+name))
		if name != "" && !slices.Contains(s.NetworkSources, name) {
			s.NetworkSources = append(s.NetworkSources, name)
		}
	}
	for _, x := range d.all("devices", "hostdev") {
		a := x.get("source", "address")
		id := x.get("source", "vendor").val("id") + ":" + x.get("source", "product").val("id")
		if x.val("type") == "pci" {
			id = strings.TrimPrefix(a.val("bus"), "0x") + ":" + strings.TrimPrefix(a.val("slot"), "0x") + "." + strings.TrimPrefix(a.val("function"), "0x")
		}
		s.Passthrough = append(s.Passthrough, clip(x.val("type")+" "+id))
	}
	for _, x := range d.all("devices", "filesystem") {
		s.Shares = append(s.Shares, clip(x.get("source").val("dir")))
	}
	return s
}
