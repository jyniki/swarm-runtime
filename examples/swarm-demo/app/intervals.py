def merge(ranges):
    out = []
    for a,b in sorted(ranges):
        if a >= b:
            raise ValueError('empty interval')
        if out and a <= out[-1][1]:
            out[-1] = (out[-1][0], max(out[-1][1], b))
        else:
            out.append((a,b))
    return out
