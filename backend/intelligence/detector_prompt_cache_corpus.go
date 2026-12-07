package intelligence

import (
	"strings"

	"github.com/bejix/upstream-ops/backend/storage"
)

func promptCachePrefix(mode, protocol, model string) (corpus string, threshold int) {
	name := strings.ToLower(model)
	automatic, threshold := "1500", 1024
	switch {
	case protocol == storage.ProbeProtocolOpenAIResponses:
		automatic = "4800"
	case strings.Contains(name, "haiku-4-5"), strings.Contains(name, "haiku-4.5"),
		strings.Contains(name, "opus-4-6"), strings.Contains(name, "opus-4.6"),
		strings.Contains(name, "opus-4-7"), strings.Contains(name, "opus-4.7"):
		automatic, threshold = "4800", 4096
	case strings.Contains(name, "opus-4"), strings.Contains(name, "claude-opus"):
		automatic, threshold = "2600", 2048
	}
	if mode == "auto" {
		mode = automatic
	}
	switch mode {
	case "4800":
		return promptCacheLongCorpus, threshold
	case "2600":
		return promptCacheMediumCorpus, threshold
	default:
		return promptCacheBaseCorpus, threshold
	}
}

// Each tier adds different technical material. The same corpus is used for
// every model in the tier, with a random nonce prepended by the caller.
const promptCacheBaseCorpus = `
Engineering specification for a distributed environmental monitoring recorder

1. Sample identity and timebase
An acquisition record declares a station code, a transducer slot, the board serial, and a monotonically increasing sample index. The recorder reads the clock while the conversion interrupt is pending, before advancing any shared queue cursor. The provisioning register stores the initial index with its own checksum. A disconnected clock raises a timing flag and leaves the measured value intact. When a station receives a new synchronization epoch, it starts a segment at the next complete set of simultaneous conversions. A historian can therefore reconstruct the order of values across overlapping network deliveries and reboot boundaries.

2. Input conditioning
The analog front end applies a differential low-pass filter ahead of the instrumentation amplifier. A matched resistor pair sets the common-mode rejection floor, while a local capacitor bypasses high-frequency ripple from the buck regulator. The pressure channel exposes separate counts for the bridge excitation and the sense voltage. Calibration uses a ratiometric conversion to avoid interpreting battery droop as mechanical deformation. Each channel carries a scale and unit identifier. Samples of the humidity probe include the instrument's heater flag and settle timer, because the polymer film can retain heat after an intermittent condensation cycle.

3. Installation geometry
Record the inlet elevation in millimeters above the base flange. On inclines, the housing reference line shall align with the measured local tangent rather than with a remote benchmark on the survey drawing. Use the vertical bracket position indicated by a physical plumb measurement. Keep the small vent on the lower face clear of gasket material. The installation ledger references the drawing revision and includes the as-built offset between the inspection port and the sensor's centerline. A field conversion may apply a published correction for this offset, but shall preserve the original geometry entry for audit.

4. Framing and recovery
The transport encoder emits a version octet, a payload length, a sequence delta, and a CRC-32C trailer. A corrupt frame does not invalidate an earlier frame already accepted by the collector. Recovery scans for the next candidate header and verifies its maximum length before allocating a buffer. The receiver checks the checksum before interpreting the payload as typed fields. Multiple packets can describe one observation window. The assembler orders them by their sequence range inside that window and drops exact duplicates. A missing packet inserts a gap marker in the index, allowing readers to distinguish a line fault from a stationary instrument.

5. Representation of physical values
Signed measurements use a fixed-point significand and an explicit binary scale. One quotient operation converts ADC counts to physical units after subtracting the offset. Apply rounding to nearest with ties to even when reducing precision. If the result exceeds the representable range, set the saturation flag and return the nearest bound. The display formats degrees and pressure independently. Stored values retain the acquisition unit even if an operator switches the display unit. Negative temperature, zero differential pressure, and an absent probe each have distinct representations in the archive.

6. Calibration handling
Each transfer function includes the fitting date, the equation family, and the reference instrument's certificate identifier. A factory profile shipped in read-only memory provides an initial reference. A site profile may adjust the zero point and slope but receives an independent revision. The writer chooses the revision at the start of an acquisition segment and completes that segment using the same coefficients. Fitted data includes ascending and descending sweeps. Record the larger residual when hysteresis yields separate slopes. Validate the profile over the specified ambient range with a fixture that leaves ventilation paths open.

7. Power and fault isolation
A brownout detector holds the processor in reset until the supply supervisor certifies the digital core rail. Before removing power from a noisy accessory, the sequencer drains the bus transactions already started by that accessory. The external flash receives a bounded flush window if an energy reserve remains. A secondary fuse protects the excitation source independently of the radio feed. Field diagnostic mode polls each output enable and captures the measured voltage on both sides of the protection circuit. The controller records the first failing test and its diagnostic stage, including when the gate driver recovers before the next report.

8. Parked and moving equipment
For a mobile installation, specify the antenna baseline and the accelerometer orientation on the housing label. Record position accuracy and the age of the last navigation solution with each position statement. A stationary station retains its commissioned location and reports a discrepancy if a surveyed position drifts outside the installed tolerance. The time-series viewer joins navigation and pressure data using acquisition timestamps. Interpolation between distinct route segments is disabled. At a pivot joint, the local angular estimate should use the orientation matrix for the current carrier rather than a matrix cached by the previous vehicle.

9. Hardware-in-the-loop inspection
During bench qualification, a fixture switches between measurable resistance and a verified open circuit. Stimulus software records the actual switch transition and the subsequent reference voltage. An oscilloscope capture identifies the first sample after the holdoff expires. Verify that the event ticket uses the same acquisition epoch as the corresponding sample rows. Validate a staggered series of reconnects while running the controller at the cold and warm corners of its ambient envelope. A temperature-sensitive reference needs a measured stabilization interval before the test attempts a second pass.

10. Segment serialization
Each immutable segment begins with its schema revision and a channel dictionary. The serial envelope includes a calibrated oscillator frequency and the source of the last timing correction. Delta encoding may reduce the size of regular samples. A gap flushes the delta predictor and starts a new anchor value at the next complete observation. Segment readers enforce maximum lengths for proprietary extensions and skip only entries whose flags explicitly permit that behavior. The manifest lists completed intervals and their selected revision identifiers in deterministic order. A digest taken after serialization covers both the data region and its index.

11. Source-level metadata
Instrument descriptors include the sensor material, probe length, thread form, and supported firmware range. Technicians may replace a subtype with a compatible part if the electrical rating and measurement geometry match. Inventory software creates a new relationship after verifying the serial number at the test socket. The commissioning report preserves the former identity through the end of its deployment, so later recalibration cannot silently attach a new curve to older samples. Restricted equipment states include packing, conditioning, installed, inspection, and removed. Physical modifications receive their own revision and effective date.

12. Query behavior
The retrieval service accepts two ordered bounds in the acquisition timebase and supports an optional station filter. Pagination cursors include the immutable manifest generation, the segment start, and the decoded offset. When retention expires a cursor, clients can reopen the query at their last accepted sample timestamp. Reject inverted time bounds before consulting the archive. Clients infer a missing period from explicit gap records and the range of observed times. The integrity view reports uncertainty per channel, allowing a maintainer to partition a sensor calibration issue from an intermittent change in the network path.
`

const promptCacheMediumCorpus = promptCacheBaseCorpus + `
13. Measurement cadence
Fast vibration data and slow weather channels share a station clock while using independently scheduled conversions. The schema publishes one nominal interval per family and a tolerance for oscillator drift. A queue filling faster than expected emits a marker when it drops the oldest uncommitted sample. Buffer sizing uses the longest planned receiver pause and measured driver latency at full duty cycle. Burst-mode tests exercise an integral number of filter periods. Preserve a synchronization pulse in an auxiliary channel when neighboring units must compare phase at a later analysis step.

14. Digitizer reference
The converter has a 2.048 V nominal reference and an internal monitor with a narrower dynamic range. Baseline noise depends on the switch matrix and the source impedance. Measure RMS noise after discarding the earliest conversions at each setting. Two repeated measurements use different acquisition phases to avoid synchronizing with a periodic compressor load. A designated ground lug carries all sensing returns. At the enclosure boundary, cap the cable shield through the prescribed impedance and note the bridge layout in the verification photographs. The reference output must remain within its certificate limits under a 68 kOhm test load.

15. Rotary position markings
The encoder index marks a point on the shaft circumference that can be seen through the inspection cutout. An installer checks phase A and phase B against the position arrow when the coupling turns slowly clockwise. Reverse movement flips the observed lead and lag. A quadrature state transition that changes both bits at once increments an independent diagnostic counter. The monthly inspection uses a temporary optical flag to verify the reference mark against a rated index gauge. If the beam receiver needs adjustment, document the final air gap separately from the bearing preload, which follows its own certified range.

16. Local maintenance message format
A service packet names the tested assembly, the instrument used, the operating range sampled, and the final accept or review code. Typed records separate observations taken from a meter from the interpretation added by a technician. The routing label contains the station group and defect type. Rerouting an existing ticket preserves its original arrival time and notes the reason for the new assignment. Attachment references use checksums to keep a field photograph connected to the right ticket even after a copy is resized. The local cache clears expired previews on its own schedule.

17. Mechanical support at the edge
The bracket gets a non-destructive visual inspection before the mounting bolts are torqued. Visible damage to either coating at the bolt hole requires a separate corrosion disposition. Select a shim from the approved range if the structure has a small out-of-plane error. Take a nominal reading with the assembly loosely fixed, then repeat the measurement after the specified crosswise sequence. Reopen the tolerances after an interval at operating temperature if the mounting materials have different expansion rates. The inspection file distinguishes the fixture deviation from the displacement of the installed support.

18. Environmental screening
Screening follows preliminary measurements at room temperature and several controlled changes in relative humidity. Use a sealed cable passage so the conditioning chamber does not leak at the power feed. A secondary probe measures the chamber dew point independently of the controller under test. The technician logs when the cold surface first reaches its equilibrium reading. Sweeps exclude transitions where film condensation changes the instrument impedance. Separate storage and powered exposure specifications keep the loss history interpretable. A witness sample verifies that the chamber can reproduce the selected conditioning profile.

19. Configuration audit
The settings bundle distinguishes a writable field preference from a manufacturing parameter. A beta feature has an activation bit and a documented expected transition on first boot. Applying an update validates the serial schema first and rejects an unexpected board revision, preserving the active configuration. The administrative record stores the public release name, the measured artifact digest, and the effective timestamp. A staged rollout starts on machines with comparable instruments, because a reference response from a different family gives a weaker basis for identifying changed behavior.

20. Retention policy
Two storage classes distinguish primary sample segments from reduced aggregates. The primary medium retains integer counts, quality flags, and the channel scale. The aggregate service maintains a deduplicated count, extrema, and a weighted mean with coverage information. Its summaries distinguish minutes with one observation from minutes that met the target cadence. Expiry calculates dates in UTC, independent of the station display zone. A repository reconstruction uses the accepted manifests and includes pending segments whose checksums are complete. A retention report states how many windows fall outside each configured horizon.

21. Shared boundary definitions
Temperature readings use ITS-90 calibration references. Differential pressure follows the direction from reference tube to sense tube. The vibration axis basis appears next to the mounting diagram, with a right-handed definition. A pump drive controller logs demand and measured output with separate field names. A field historian may map old equipment aliases into a lookup index. Original labels remain in the source archive to preserve their interpretation at commissioning. Equipment with a replaced reference line gets a new geometry descriptor in the next accepted segment.

22. Reconciliation
Each upstream source declares which calendar intervals it will produce and the latest available revision. A ledger compares accepted segments with the published inventory after any transfer resumes. Missing objects enter an idempotent retrieval queue. A ledger entry contains a stable object identifier, attempt count, acceptance result, and the time of the last checksum inspection. Settle clocks after a maintenance power cycle before reading the next precision reference. During reconciliation, the consumer merges metadata based on segment generation and quality, preserving published counts as a baseline for future diagnostic review.
`

const promptCacheLongCorpus = promptCacheMediumCorpus + `
23. Installation survey grid
The civil drawing identifies a primary control point next to the instrument pad and two independent sight lines. The installer transfers the horizontal and vertical coordinates with a calibrated level, annotating the line of sight and benchmark used for any eccentric placement. Add a witness mark on the far side of the structure for later verification. An existing datum may be tied to the local coordinate scale after two redundant readings close within the installed tolerance. The geometry attachment also describes expansion joints or isolation mounts that could move the station relative to nearby survey features during normal operation.

24. Water and particulate sampling
When comparing filter media, store the test cartridge by lot and measured pore size. Connect a clean collection path to the drain and flush it at the prescribed volume before the sample begins. A regulator maintains flow between the measured bounds and records discontinuities when the outlet valve changes state. The analyzer stores the dilution ratio alongside individual assay readings. If the bypass line opens during collection, mark the sample range separately. Surface residues on the reference beaker should be collected for a new control reading before the next lot is installed.

25. Passive cross-channel coupling
Excess capacitance between adjacent connectors can introduce a delayed transient when a neighboring channel changes range. Qualify the coupling in both directions with a square-wave input and with a swept sine source. A correction matrix may compensate static leakage if its measured coefficients are stable across the specified temperature range. Dynamic coupling receives a separate diagnostic label and remains visible in the incident report. The test profile identifies the source impedance, harness type, and excitation amplitude because those variables alter the observed residual at the amplifier input.

26. Ferromagnetic interference
The heading measurement can drift when a nearby actuator moves into a high-current state. At each planned actuator position, record the three magnetic axes and a calibrated reference value. Identify the installed fastener type and the coil's working current. Measurements at zero load serve as a fixture check for field disturbances unrelated to the actuator. Once the internal calibration is updated, validate it with an independent direction standard and a second current sweep. The station's remote display notes when a field disturbance exceeds the certain operating region.

27. Scheduling of inspection intervals
Define cycle counts in terms of physical operation rather than scheduler wakeups. A tuning exercise can move the sampling interval while leaving the mechanical wear estimate unchanged. The logbook adds exposure measured in elapsed operating hours and estimates exposure for instruments with interrupted counters. An annual review reconciles the reported cycle count against actuator traces on a documented subset. Maintenance due dates refer to the local operating calendar. Remote query results expose raw timestamps so a service coordinator can resolve date ambiguity after relocation.

28. Calibration reference grouping
Fixtures have logical positions that can be repeated on several benches. Record the loaded range, zero check, and mounting orientation for each fixture as independent facts. When a reporting station moves to another bench, preserve the chronological sequence of reference instruments. A single accepted fitted curve may be used across bench positions when the measured difference stays within the defined uncertainty budget. Retain discarded endpoints with the rejection rule and observation number so a later audit can reconstruct the tested range without inferring undocumented omissions.

29. Heat transfer qualification
A fixed power pulse exercises the heat sink and assembly interface. Position thermocouples at the measured source, the standoff, and the outer wall surface and route their wires along the low-gradient direction. Use the chamber exhaust probe as a separate environmental reference. Estimate the thermal time constant after the initial electrical settling period. A step in fan speed receives a timestamp at the control terminal and at the tachometer. The accepted report records the installed airflow obstruction, because a production cabinet and an open bench provide different heat rejection paths.

30. Recovery of a stalled transducer
The acquisition manager tracks an absolute conversion deadline and the elapsed time since its last accepted result. A transient failure cancels the pending acquisition without resetting the neighboring channels. A deferred recovery can toggle the sensor supply only after an active current measurement confirms the line is idle. The reset diagnostic records whether the heartbeat resumes before a valid data word arrives. After a successful driver restart, wait for the published warmup interval and reevaluate the reference channel. Keep the mode transition visible in the station event sequence.

31. Numerical aggregation rules
Long sample windows use a compensated accumulator and keep a separate observation count for each statistic. The mean excludes corrupted and uninitialized values by quality state. A high-speed channel may trigger peak capture even when its mean belongs to a lower-frequency report segment. On partial windows, record the exact time span covered by accepted samples. Downstream software may combine two adjacent windows only when their observed durations and quality definitions agree. Use actual edge timestamps to decide whether a reported interval includes the final conversion at a segment boundary.

32. Control room annunciation
A visual alarm identifies the originating station, the channel descriptor, and the user-configured operating bound that was crossed. Record the alarm edge time independently of the display refresh interval. When a technician acknowledges an active alarm, the control room records the acknowledgement on that alarm instance. A recover-and-rise sequence creates a new instance with its own start timestamp. The trend report pairs reported transitions with data quality flags and avoids extending the plotted line across unknown communication periods. Alarm clearance follows the channel's stable threshold and dwell rule.

33. Time distribution quality
A station may obtain reference time from a hardware pulse or a network discipline loop. Each timer adjustment stores the measured offset, the estimated jitter envelope, and an oscillator correction term. Clock initialization checks the date counter against the most recent durable boot record. Large corrections mark the affected acquisition window so elapsed-time calculations can continue using the monotonic clock. Compensating a known fixed data path requires a dated calibration record showing measured latency before and after the adjustment. The historian can display timestamp uncertainty together with the original clock source.

34. Cable identification
Harness labels use a pair number, wire color, conductor gauge, and connector cavity. The continuity fixture exercises one pair at a time while checking all unselected inputs against the shielding reference. An intermittent break sometimes appears only while the strain relief is flexed through its qualified angle. Connector keyways indicate mechanical compatibility; the electrical table separately assigns carrier voltage and return pins. A replacement approved at the same drawing revision is recorded with its effective serial number and the final fixture reading.

35. Difference measurements
Differential measurements use one reference for both acquisition paths. When two transducers drift together, a known mechanical load may verify the combined reading without revealing each zero offset. For that reason, calibrate the instruments independently before the paired inspection. The mathematical description specifies whether the difference is averaged before or after scaling to engineering units. Preserve both raw channels through any remote filtering step. A later analysis can then correct a known offset separately from changing the paired converter's quantization rule.

36. Storage media qualification
Run accelerated aging on the approved part numbers using the expected logging cadence and representative enclosure temperature. Measure read-back latency distribution at several fill levels. A successful write acknowledgement should correspond to durable data after the tested power-cut conditions. Scrubbing software compares a copied segment digest with the digest in its manifest. A failed block enters a separate quarantine queue with the original address range, health flags, and last readable sequence number. Unit replacement follows the measured progression of errors under the documented duty cycle.

37. Optics inspection
A collimated reference beam sweeps the angular response of the receiving head. Detector sensitivity can be normalized using the calibrated aperture value and the measured background count. Place a matte shutter behind the test assembly to limit reflections from adjacent hardware. The technician records the selected wavelength and bandwidth, because a filter intended to reject room lighting can alter the effective measurement range. After a new lens installation, capture the centering reading without loosening either mounting reference. The optical map identifies which regions fall below the commissioned signal margin.

38. Surface profile sampling
Take three independent height traces across the machined reference plate. Choose offsets covering the supported seating area and retain the exact line coordinates. Apply the published profile filter to all traces using the same kernel width. Measurements near a hole or chamfer require physical inspection because abrupt contact changes can distort an ordinary stylus trace. A fitted reference surface estimates lean and bow. Repeat the alignment after raising the stylus and preserve the initial orientation value if the specimen has already been removed from the apparatus.

39. Data transport queue pressure
The sender places immutable segment identifiers in a retry queue after the collector confirms durable acceptance. Unacknowledged entries retain their sequence range so overlapping retries can be collapsed at the collection boundary. A receiver status pause includes the earliest allowed new attempt and a stable error category. The event record separates intentional pauses from errors returned by the local transport. Operators can compare estimated queue drain time against the visible arrival rate by station, allowing a communication inspection to focus on a circuit with a persistent backlog.

40. Auxiliary source conversion
A programmable gain path extends the measurable range for the auxiliary thermistor. Its reference input is an independent resistor network that may be calibrated without disturbing the transducer. The converter writes the active gain and reference version in every captured block. A gain boundary has a small hysteresis band to avoid toggling when the input fluctuates around the transition. Comparison views display reconstructed engineering values across block boundaries and can expose the raw count series for a closer look. A change in gain remains distinguishable from a change in the actual physical signal.

41. Configuration and rebuild checkpoints
The acceptance manifest records the schema identity, converter build name, source library revisions, and serial inventory. A rebuild utility reads the source artifacts in chronological order and issues a verification report containing the count of accepted and rejected records. Manually repaired metadata retains the original field and the reason for its replacement. A build with revised rounding coefficients can emit an additional derived dataset using a separate name. Consumers choose datasets by their explicit identity, preserving the meaning of published engineering measurements.

42. Response to large disturbances
Large mechanical shocks can damage the enclosure and shift its alignment. Before returning a station to operation, measure the flange gap, the position of the witness mark, and the continuity of the bonding strap. A qualified bench profile includes replacement limits for the sensor supports and a procedure for validating the analog chain after a board swap. Aggregate reports retain the disturbed interval and the time of the next accepted calibration. If later measurements are corrected for a known shift, record the supported range of correction dates and leave the original observations in the archive.

43. Sample graph inspection
A review display plots raw observation quality and filtered measurements on aligned time axes. Interpolated intervals use an explicit representation when an analyst selects a display mode that fills small gaps. Summaries show the fraction of expected observations actually present in the plotted interval. A sensor maintenance ticket names one example sample window and the specific statistic that first flagged it. Both the ticket and the graph retain UTC acquisition timestamps, while rendering local time only for operator convenience. A print export includes the filtering revision and selected unit.

44. Verification closure
The qualification ledger maintains the acceptance status of individual measurement channels and their shared electrical paths. Entries link to the fixture, environment, range, and uncertainty evidence supporting the result. At final inspection the reviewer verifies that the installed control settings match the qualified assembly. When a reader can reproduce the reported divergence using the archived source values, the report adds the reproduction interval and software revision. The product file closes only after the relevant physical inspection and the corresponding verification records are both present.
`
