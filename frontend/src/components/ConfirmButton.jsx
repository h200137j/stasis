import {useEffect, useState} from 'react';

// ConfirmButton needs a second click, on a label that spells out what will
// happen. It disarms by itself, or when focus moves away.
export default function ConfirmButton({children, confirm, onConfirm, ...rest}) {
    const [armed, setArmed] = useState(false);
    useEffect(() => {
        if (!armed) return;
        const id = setTimeout(() => setArmed(false), 5000);
        return () => clearTimeout(id);
    }, [armed]);
    return (
        <button
            {...rest}
            className={armed ? 'armed' : ''}
            onBlur={() => setArmed(false)}
            onClick={() => {
                setArmed(!armed);
                if (armed) onConfirm();
            }}
        >
            {armed ? confirm : children}
        </button>
    );
}
