"""Turn a folder of calibration recordings into the calibration file the filter reads."""
import os, time
import frames, model

def calibrate(capdir):
    frames.CAP = capdir
    need = model.ONE + model.TWO
    missing = [n for n in need if not os.path.exists(os.path.join(capdir, n + ".csv"))]
    if missing: raise SystemExit("recordings missing in %s: %s (run calibrate.py without --set)" % (capdir, ", ".join(missing)))
    llr, _ = model.train()
    return {
        "version": 1, "made": time.strftime("%Y-%m-%d %H:%M"),
        "range": frames.pad_range(capdir),            # x0, x1, y0, y1 that a finger really reaches
        "hmm": {"count": [llr[0][k] for k in (1, 2, 3)], "pb": model.PB,
                "press": [llr[1][i] for i in range(len(model.PB))],
                "slot": [llr[2][k] for k in ("none", "first", "near", "far")]},
    }
