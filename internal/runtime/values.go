package runtime

const valueIntBytes = 4
const valueLenOffset = valueIntBytes
const valueCapOffset = 2 * valueIntBytes
const valueStringBytes = 2 * valueIntBytes
const valueSliceBytes = 3 * valueIntBytes
const valueSliceData = (valueSliceBytes + 7) &^ 7
const valueStringIterOffset = valueStringBytes
const valueStringIterBytes = valueStringBytes + 4
