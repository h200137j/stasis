import {useState} from 'react';
import './App.css';
import Picker from './components/Picker';
import Dashboard from './components/Dashboard';
import AlertModal from './components/AlertModal';

function App() {
    // Monitoring starts on its own in the Go backend (default-matched
    // processes are tracked before the window ever opens), so Dashboard is
    // the landing view; Picker is only for adding more processes.
    const [view, setView] = useState('dashboard');

    return (
        <div id="App">
            <div className="app-bg" aria-hidden="true"/>
            <div className="view" key={view}>
                {view === 'picker'
                    ? <Picker onStarted={() => setView('dashboard')}/>
                    : <Dashboard onAddMore={() => setView('picker')}/>}
            </div>
            <AlertModal/>
        </div>
    );
}

export default App;
